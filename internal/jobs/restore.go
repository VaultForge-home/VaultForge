package jobs

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/VaultForge-home/vaultforge/internal/config"
	"github.com/VaultForge-home/vaultforge/internal/engine/files"
)

// RestoreID is the progress/history key for restores.
const RestoreID = "restore"

// SystemExcludes are never written back over a running or rebuilt server:
// they belong to the machine (boot, kernel modules, disks, network, the
// NetBird identity and VaultForge's own state) rather than to its data.
var SystemExcludes = []string{
	"/boot", "/lib/modules", "/usr/lib/modules", "/etc/fstab", "/etc/crypttab",
	"/etc/netplan", "/etc/network/interfaces", "/etc/cloud", "/etc/machine-id",
	"/etc/hostname", "/etc/hosts", "/etc/resolv.conf",
	"/etc/netbird", "/var/lib/netbird", "/etc/vaultforge", "/var/lib/vaultforge",
	"/var/backups/vaultforge", "/usr/local/bin/vaultforge-agent", "/etc/default/grub", "/etc/initramfs-tools",
	"/proc", "/sys", "/dev", "/run", "/tmp",
}

// RestoreRequest is POST /v1/restore.
type RestoreRequest struct {
	// Source is "local" or the name of an S3 target.
	Source   string `json:"source"`
	Snapshot string `json:"snapshot"` // id or "latest"
	// Kind: "files" (selected paths) or "server" (everything, in place).
	Kind  string   `json:"kind"`
	Paths []string `json:"paths"`
	// Mode for files: "side" (next to originals), "inplace", or "download" (zip).
	Mode string `json:"mode"`
	// Safety takes a backup of the server as it is now, first.
	Safety bool `json:"safety"`
	// StopDocker stops Docker during the restore and starts it after.
	StopDocker bool `json:"stop_docker"`
	// Confirm must equal the server name for Kind "server".
	Confirm string `json:"confirm"`
}

// RestoreResult is recorded in history and returned to the app.
type RestoreResult struct {
	Path    string `json:"path,omitempty"`    // where files went (side mode)
	Archive string `json:"archive,omitempty"` // zip name for download mode
}

// ResticFor returns a restic handle for the local repository or a target.
func (r *Runner) ResticFor(source string) (*files.Restic, error) {
	if source == "" || source == "local" {
		return r.Restic(), nil
	}
	t := r.target(source)
	if t == nil {
		return nil, fmt.Errorf("no target named %q", source)
	}
	return RemoteRestic(r.Cfg, *t, r.Cfg.ServerName), nil
}

// RemoteRestic opens server's repository inside an S3 target, read
// directly from the bucket. This works even when the server is gone.
func RemoteRestic(cfg *config.Config, t config.S3Target, server string) *files.Restic {
	scheme := "http"
	if t.UseSSL {
		scheme = "https"
	}
	prefix := strings.Trim(t.Prefix+"/"+server+"/files", "/")
	region := t.Region
	if region == "" {
		region = "us-east-1"
	}
	return &files.Restic{
		Binary:       cfg.Restic.Binary,
		Repo:         fmt.Sprintf("s3:%s://%s/%s/%s", scheme, t.Endpoint, t.Bucket, prefix),
		PasswordFile: cfg.Restic.PasswordFile,
		Env:          []string{"AWS_ACCESS_KEY_ID=" + t.AccessKey, "AWS_SECRET_ACCESS_KEY=" + t.SecretKey, "AWS_DEFAULT_REGION=" + region},
	}
}

// RestoreDir is where side-by-side restores and zips go.
func (r *Runner) RestoreDir() string { return filepath.Join(r.Cfg.DataDir, "restores") }

// Restore runs a restore. It blocks until done; the API calls it in the
// background and the app follows it through /v1/status.
func (r *Runner) Restore(ctx context.Context, req RestoreRequest) (Run, error) {
	if err := validateRestore(r.Cfg.ServerName, req); err != nil {
		return Run{}, err
	}
	r.mu.Lock()
	if len(r.running) > 0 {
		r.mu.Unlock()
		return Run{}, ErrBusy
	}
	r.running[RestoreID] = true
	r.progress[RestoreID] = &Progress{Phase: "Starting", Started: time.Now()}
	r.mu.Unlock()
	run := Run{JobID: RestoreID, Kind: "restore-" + req.Kind, Started: time.Now(), Status: Running}

	res, err := r.restore(ctx, req, &run)
	r.mu.Lock()
	delete(r.running, RestoreID)
	delete(r.progress, RestoreID)
	r.mu.Unlock()
	if err != nil {
		run.Status, run.Message = Failed, err.Error()
	} else {
		run.Status = Succeeded
		switch {
		case res.Archive != "":
			run.Message = "ready to download: " + res.Archive
		case res.Path != "":
			run.Message = "restored to " + res.Path
		default:
			run.Message = "restored in place from " + req.Source
		}
		run.Copies = []string{req.Source}
	}
	run.Finished = time.Now()
	r.record(run)
	return run, err
}

func validateRestore(server string, req RestoreRequest) error {
	switch req.Kind {
	case "files":
		if len(req.Paths) == 0 {
			return errors.New("pick at least one file or folder")
		}
		for _, p := range req.Paths {
			if !strings.HasPrefix(p, "/") || strings.Contains(p, "..") {
				return fmt.Errorf("bad path %q", p)
			}
		}
		switch req.Mode {
		case "side", "inplace", "download":
		default:
			return errors.New("mode must be side, inplace or download")
		}
	case "server":
		if req.Confirm != server {
			return fmt.Errorf("type the server name (%s) to confirm a whole-server restore", server)
		}
	default:
		return errors.New("kind must be files or server")
	}
	return nil
}

func (r *Runner) restore(ctx context.Context, req RestoreRequest, run *Run) (RestoreResult, error) {
	rs, err := r.ResticFor(req.Source)
	if err != nil {
		return RestoreResult{}, err
	}
	snap := req.Snapshot
	if snap == "" {
		snap = "latest"
	}
	inPlace := req.Kind == "server" || req.Mode == "inplace"

	if req.Safety && inPlace {
		r.setProgress(RestoreID, "Safety backup of the current state", 0, 0)
		if err := r.safetySnapshot(ctx); err != nil {
			return RestoreResult{}, fmt.Errorf("safety backup failed, nothing was changed: %w", err)
		}
	}
	if req.StopDocker && inPlace && runtime.GOOS == "linux" {
		r.setProgress(RestoreID, "Stopping Docker", 0, 0)
		if err := exec.CommandContext(ctx, "systemctl", "stop", "docker.socket", "docker").Run(); err == nil {
			defer exec.Command("systemctl", "start", "docker").Run()
		}
	}

	rs.OnStatus = func(st files.Status) {
		done := st.BytesRestored
		if done == 0 {
			done = st.BytesDone
		}
		r.setProgress(RestoreID, "Restoring from "+req.Source, done, st.TotalBytes)
	}
	var res RestoreResult
	target := "/"
	if !inPlace {
		target = filepath.Join(r.RestoreDir(), time.Now().Format("20060102-150405"))
		res.Path = target
	}
	var include, exclude []string
	if req.Kind == "files" {
		include = req.Paths
	} else {
		exclude = SystemExcludes
	}
	if err := rs.Restore(ctx, snap, target, include, exclude); err != nil {
		return res, err
	}
	if req.Kind == "server" && runtime.GOOS == "linux" {
		// restored unit files must be picked up before services restart
		_ = exec.CommandContext(ctx, "systemctl", "daemon-reload").Run()
	}
	if req.Mode == "download" {
		r.setProgress(RestoreID, "Packing a zip", 0, 0)
		name := filepath.Base(target) + ".zip"
		if err := zipDir(target, filepath.Join(r.RestoreDir(), name)); err != nil {
			return res, err
		}
		os.RemoveAll(target)
		res = RestoreResult{Archive: name}
	}
	return res, nil
}

// safetySnapshot backs up the current state with the first files job,
// without the replication step.
func (r *Runner) safetySnapshot(ctx context.Context) error {
	var paths, excludes []string
	for _, j := range r.Cfg.Jobs {
		if j.Kind == config.KindFiles {
			paths, excludes = j.Paths, j.Excludes
			break
		}
	}
	if len(paths) == 0 {
		paths = []string{"/"}
	}
	rs := r.Restic()
	if err := rs.Init(ctx); err != nil {
		return err
	}
	rs.OnStatus = func(st files.Status) {
		r.setProgress(RestoreID, "Safety backup of the current state", st.BytesDone, st.TotalBytes)
	}
	_, err := rs.Backup(ctx, paths, excludes, []string{"pre-restore"})
	return err
}

// zipDir packs dir into a zip file.
func zipDir(dir, out string) error {
	f, err := os.OpenFile(out, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	err = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || !info.Mode().IsRegular() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		h, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		h.Name = path.Clean(filepath.ToSlash(rel))
		h.Method = zip.Deflate
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		src, err := os.Open(p)
		if err != nil {
			return err
		}
		defer src.Close()
		_, err = io.Copy(w, src)
		return err
	})
	if cerr := zw.Close(); err == nil {
		err = cerr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
