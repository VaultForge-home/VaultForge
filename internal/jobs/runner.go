// Package jobs runs backup jobs end to end: hooks, snapshot or image,
// retention, then replication to every S3 target.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/VaultForge-home/vaultforge/internal/config"
	"github.com/VaultForge-home/vaultforge/internal/engine/block"
	"github.com/VaultForge-home/vaultforge/internal/engine/files"
	"github.com/VaultForge-home/vaultforge/internal/storage"
	"github.com/VaultForge-home/vaultforge/internal/vmexport"
)

// Status of a run.
type Status string

const (
	Running   Status = "running"
	Succeeded Status = "succeeded"
	Warning   Status = "warning" // backup OK locally, a replication failed
	Failed    Status = "failed"
)

// Run is one execution of a job, as shown in the desktop app.
type Run struct {
	JobID    string    `json:"job_id"`
	Kind     string    `json:"kind"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitempty"`
	Status   Status    `json:"status"`
	Message  string    `json:"message"`
	Bytes    int64     `json:"bytes"`
	Copies   []string  `json:"copies"` // "local", then each target that succeeded
}

// Progress is the live state of a running job, shown in the desktop app.
type Progress struct {
	Phase      string    `json:"phase"` // "Backing up files", "Uploading to rustfs", …
	Percent    float64   `json:"percent"`
	BytesDone  int64     `json:"bytes_done"`
	BytesTotal int64     `json:"bytes_total"`
	Started    time.Time `json:"started"`
}

// ErrBusy means the job is already running.
var ErrBusy = errors.New("job is already running")

// Runner executes jobs. It is safe for concurrent use.
type Runner struct {
	Cfg *config.Config
	Log *slog.Logger
	// QemuImg is the path to qemu-img; empty means look it up on PATH.
	QemuImg string

	mu       sync.Mutex
	running  map[string]bool
	progress map[string]*Progress
	history  []Run
}

// NewRunner loads previous history from DataDir if present.
func NewRunner(cfg *config.Config, log *slog.Logger) *Runner {
	r := &Runner{Cfg: cfg, Log: log, running: map[string]bool{}, progress: map[string]*Progress{}}
	if b, err := os.ReadFile(r.historyPath()); err == nil {
		_ = json.Unmarshal(b, &r.history)
	}
	return r
}

func (r *Runner) historyPath() string { return filepath.Join(r.Cfg.DataDir, "history.json") }

// ServerDir is this server's folder in the local repository.
func (r *Runner) ServerDir() string { return filepath.Join(r.Cfg.Local.Path, r.Cfg.ServerName) }

// Restic returns the file-snapshot engine for the local repository.
func (r *Runner) Restic() *files.Restic {
	return &files.Restic{Binary: r.Cfg.Restic.Binary, Repo: filepath.Join(r.ServerDir(), "files"), PasswordFile: r.Cfg.Restic.PasswordFile}
}

// History returns the most recent runs, newest first.
func (r *Runner) History(limit int) []Run {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Run, len(r.history))
	copy(out, r.history)
	sort.Slice(out, func(i, j int) bool { return out[i].Started.After(out[j].Started) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Busy reports whether any job is in progress.
func (r *Runner) Busy() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.running) > 0
}

// Progress returns a copy of a running job's progress, or nil.
func (r *Runner) Progress(id string) *Progress {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.progress[id]; ok {
		c := *p
		return &c
	}
	return nil
}

func (r *Runner) setProgress(id, phase string, done, total int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.progress[id]
	if !ok {
		return
	}
	p.Phase, p.BytesDone, p.BytesTotal = phase, done, total
	if total > 0 {
		p.Percent = float64(done) / float64(total) * 100
	} else {
		p.Percent = 0
	}
}

// IsRunning reports whether a job is in progress.
func (r *Runner) IsRunning(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running[id]
}

func (r *Runner) job(id string) (*config.Job, error) {
	for i := range r.Cfg.Jobs {
		if r.Cfg.Jobs[i].ID == id {
			return &r.Cfg.Jobs[i], nil
		}
	}
	return nil, fmt.Errorf("no job %q", id)
}

// RunJob executes a job and records the result. It blocks until done.
func (r *Runner) RunJob(ctx context.Context, id string) (Run, error) {
	j, err := r.job(id)
	if err != nil {
		return Run{}, err
	}
	r.mu.Lock()
	if r.running[id] {
		r.mu.Unlock()
		return Run{}, ErrBusy
	}
	r.running[id] = true
	r.progress[id] = &Progress{Phase: "Starting", Started: time.Now()}
	r.mu.Unlock()
	defer func() { r.mu.Lock(); delete(r.running, id); delete(r.progress, id); r.mu.Unlock() }()

	ctx, cancel := context.WithTimeout(ctx, config.Timeout)
	defer cancel()

	run := Run{JobID: id, Kind: string(j.Kind), Started: time.Now(), Status: Running}
	r.Log.Info("job started", "job", id, "kind", j.Kind)

	var localDir string
	switch {
	case j.Kind == config.KindFiles:
		localDir, err = r.runFiles(ctx, j, &run)
	case j.Kind == config.KindImage && j.Stream:
		err = r.runImageStream(ctx, j, &run)
	case j.Kind == config.KindImage:
		localDir, err = r.runImage(ctx, j, &run)
	}
	if err != nil {
		run.Status, run.Message = Failed, err.Error()
	} else if j.Stream {
		run.Status = Succeeded
		run.Copies = []string{j.Targets[0]}
	} else {
		run.Status = Succeeded
		run.Copies = []string{"local"}
		r.replicate(ctx, j, localDir, &run)
	}
	run.Finished = time.Now()
	r.record(run)
	r.Log.Info("job finished", "job", id, "status", run.Status, "msg", run.Message)
	return run, err
}

func (r *Runner) record(run Run) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.history = append(r.history, run)
	if len(r.history) > 500 {
		r.history = r.history[len(r.history)-500:]
	}
	if r.Cfg.DataDir == "" {
		return
	}
	if b, err := json.MarshalIndent(r.history, "", " "); err == nil {
		_ = os.MkdirAll(r.Cfg.DataDir, 0o700)
		_ = os.WriteFile(r.historyPath(), b, 0o600)
	}
}

func (r *Runner) runFiles(ctx context.Context, j *config.Job, run *Run) (string, error) {
	if err := runHooks(ctx, j.PreHooks); err != nil {
		return "", fmt.Errorf("pre-hook: %w", err)
	}
	defer func() {
		if err := runHooks(context.WithoutCancel(ctx), j.PostHooks); err != nil {
			r.Log.Warn("post-hook failed", "job", j.ID, "err", err)
		}
	}()
	rs := r.Restic()
	if err := r.seedFromTargets(ctx, j.ID); err != nil {
		return "", err
	}
	if err := rs.Init(ctx); err != nil {
		return "", err
	}
	rs.OnStatus = func(st files.Status) {
		r.setProgress(j.ID, "Backing up files", st.BytesDone, st.TotalBytes)
	}
	res, err := rs.Backup(ctx, j.Paths, j.Excludes, []string{"job:" + j.ID})
	if err != nil {
		return "", err
	}
	run.Bytes = res.DataAdded
	run.Message = fmt.Sprintf("snapshot %s: %d new, %d changed files", short(res.SnapshotID), res.FilesNew, res.FilesChanged)
	if rt := j.Retention; rt.Daily+rt.Weekly+rt.Monthly > 0 {
		if err := rs.Forget(ctx, rt.Daily, rt.Weekly, rt.Monthly); err != nil {
			return "", fmt.Errorf("retention: %w", err)
		}
	}
	return rs.Repo, nil
}

func (r *Runner) runImage(ctx context.Context, j *config.Job, run *Run) (string, error) {
	dir := filepath.Join(r.ServerDir(), "images")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	format, err := vmexport.ParseFormat(j.Format)
	if err != nil {
		return "", err
	}
	stamp := time.Now().UTC().Format("20060102-150405")
	base := fmt.Sprintf("%s-%s-%s", r.Cfg.ServerName, j.ID, stamp)

	// Take the raw image in DataDir (not the mirrored folder) then convert.
	tmpDir := filepath.Join(r.Cfg.DataDir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return "", err
	}
	raw := filepath.Join(tmpDir, base+".raw")
	res, err := block.Image(ctx, j.Device, raw, block.Options{
		Mode: block.Mode(j.ImageMode),
		OnProgress: func(p block.Progress) {
			r.setProgress(j.ID, "Imaging "+j.Device, p.BytesRead, p.Total)
		},
	})
	if err != nil {
		return "", err
	}
	defer os.Remove(raw)

	final := filepath.Join(dir, base+"."+format.Ext())
	if format == vmexport.Raw {
		err = os.Rename(raw, final)
	} else {
		r.setProgress(j.ID, "Converting to "+string(format), 0, 0)
		err = vmexport.Convert(ctx, r.QemuImg, raw, final, format)
	}
	if err != nil {
		return "", err
	}
	run.Bytes = res.BytesWritten
	run.Message = fmt.Sprintf("disk image %s (%s, %s mode)", filepath.Base(final), humanBytes(res.Size), j.ImageMode)
	pruneImages(dir, r.Cfg.ServerName+"-"+j.ID+"-", j.KeepImages)
	return dir, nil
}

// replicate mirrors the job's local folder to each target. A failed target
// turns the run into a warning: the local copy is still good.
func (r *Runner) replicate(ctx context.Context, j *config.Job, localDir string, run *Run) {
	rel, _ := filepath.Rel(r.Cfg.Local.Path, localDir)
	var failed []string
	for _, name := range j.Targets {
		t := r.target(name)
		b, err := storage.NewS3(*t)
		if err == nil {
			_, err = storage.Mirror(ctx, localDir, b, storage.MirrorOptions{
				Prefix:         strings.Trim(t.Prefix+"/"+filepath.ToSlash(rel), "/"),
				NoDelete:       t.NoDelete,
				BytesPerSecond: int64(t.BandwidthLimitMbps) * 1_000_000 / 8,
				OnProgress: func(done, total int64) {
					r.setProgress(j.ID, "Uploading to "+name, done, total)
				},
			})
		}
		if err != nil {
			r.Log.Warn("replication failed", "job", j.ID, "target", name, "err", err)
			failed = append(failed, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		run.Copies = append(run.Copies, name)
	}
	if len(failed) > 0 {
		run.Status = Warning
		run.Message += " · replication failed: " + strings.Join(failed, "; ")
	}
}

func (r *Runner) target(name string) *config.S3Target {
	for i := range r.Cfg.Targets {
		if r.Cfg.Targets[i].Name == name {
			return &r.Cfg.Targets[i]
		}
	}
	return nil // config.Parse guarantees this does not happen
}

func runHooks(ctx context.Context, hooks []string) error {
	for _, h := range hooks {
		var c *exec.Cmd
		if runtime.GOOS == "windows" {
			c = exec.CommandContext(ctx, "cmd", "/C", h)
		} else {
			c = exec.CommandContext(ctx, "/bin/sh", "-c", h)
		}
		if out, err := c.CombinedOutput(); err != nil {
			return fmt.Errorf("%q: %v: %s", h, err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// pruneImages keeps the newest `keep` images with the given name prefix.
func pruneImages(dir, prefix string, keep int) {
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) && !strings.HasSuffix(e.Name(), ".partial") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names) // timestamps sort chronologically
	for len(names) > keep {
		os.Remove(filepath.Join(dir, names[0]))
		names = names[1:]
	}
}

func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
