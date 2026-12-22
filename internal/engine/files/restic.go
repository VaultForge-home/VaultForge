// Package files takes incremental, deduplicated, encrypted file snapshots.
//
// It drives restic (https://restic.net) against the local repository.
// restic gives us content-defined chunking, dedup, AES-256 encryption and
// integrity checks that have years of real-world testing; VaultForge adds
// scheduling, hooks, multi-target replication and the desktop app on top.
package files

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Restic runs restic commands against one repository.
type Restic struct {
	Binary       string
	Repo         string // local path, or s3:http://host:9000/bucket/prefix
	PasswordFile string
	// Env adds environment variables (S3 credentials for remote repos).
	Env []string
	// OnStatus receives live progress during Backup and Restore.
	OnStatus func(Status)
	// Overwrite is restic restore's --overwrite (always, if-changed, ...).
	// Empty uses restic's default, which reads every existing file to compare.
	Overwrite string
}

// Status is one of restic's progress messages.
type Status struct {
	Percent    float64 `json:"percent_done"`
	BytesDone  int64   `json:"bytes_done"`
	TotalBytes int64   `json:"total_bytes"`
	FilesDone  int64   `json:"files_done"`
	TotalFiles int64   `json:"total_files"`
	// restore reports these instead of bytes_done/total_bytes
	BytesRestored int64 `json:"bytes_restored"`
	FilesRestored int64 `json:"files_restored"`
	// files already up to date are skipped, not restored
	BytesSkipped int64 `json:"bytes_skipped"`
	FilesSkipped int64 `json:"files_skipped"`
}

// Fraction is how far along a backup or restore is, 0..1. Restores count
// skipped (already up to date) bytes as done.
func (s Status) Fraction() float64 {
	if s.Percent > 0 {
		return s.Percent
	}
	done := s.BytesDone
	if r := s.BytesRestored + s.BytesSkipped; r > done {
		done = r
	}
	if s.TotalBytes <= 0 {
		return 0
	}
	f := float64(done) / float64(s.TotalBytes)
	if f > 1 {
		f = 1
	}
	return f
}

// Snapshot is one restore point as restic reports it.
type Snapshot struct {
	ID       string    `json:"id"`
	ShortID  string    `json:"short_id"`
	Time     time.Time `json:"time"`
	Hostname string    `json:"hostname"`
	Paths    []string  `json:"paths"`
	Tags     []string  `json:"tags"`
}

// BackupResult summarises one run.
type BackupResult struct {
	SnapshotID     string  `json:"snapshot_id"`
	FilesNew       int     `json:"files_new"`
	FilesChanged   int     `json:"files_changed"`
	DataAdded      int64   `json:"data_added"`
	TotalBytes     int64   `json:"total_bytes_processed"`
	DurationSecond float64 `json:"total_duration"`
}

func (r *Restic) cmd(ctx context.Context, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, r.Binary, append([]string{"--repo", r.Repo}, args...)...)
	c.Env = append(append(os.Environ(), "RESTIC_PASSWORD_FILE="+r.PasswordFile), r.Env...)
	return c
}

// tailBuffer keeps only the last max bytes written to it, so a chatty or
// stuck restic cannot use up the machine's memory (the recovery ISO runs
// entirely in RAM).
type tailBuffer struct {
	max int
	b   []byte
}

func newTail(max int) *tailBuffer { return &tailBuffer{max: max} }

func (t *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if len(p) >= t.max {
		t.b = append(t.b[:0], p[len(p)-t.max:]...)
		return n, nil
	}
	if over := len(t.b) + len(p) - t.max; over > 0 {
		t.b = append(t.b[:0], t.b[over:]...)
	}
	t.b = append(t.b, p...)
	return n, nil
}

func (t *tailBuffer) Bytes() []byte { return t.b }

func (r *Restic) run(ctx context.Context, args ...string) ([]byte, error) {
	var out bytes.Buffer
	errb := newTail(64 << 10)
	c := r.cmd(ctx, args...)
	c.Stdout, c.Stderr = &out, errb
	if err := c.Run(); err != nil {
		return nil, fmt.Errorf("restic %s: %w: %s", args[0], err, bytes.TrimSpace(errb.Bytes()))
	}
	return out.Bytes(), nil
}

// Init creates the repository if it does not exist yet.
func (r *Restic) Init(ctx context.Context) error {
	if _, err := os.Stat(filepath.Join(r.Repo, "config")); err == nil {
		return nil
	}
	if err := os.MkdirAll(r.Repo, 0o700); err != nil {
		return err
	}
	_, err := r.run(ctx, "init")
	return err
}

// DefaultExcludes are paths that never belong in a system backup.
func DefaultExcludes() []string {
	if runtime.GOOS == "windows" {
		return []string{`C:\pagefile.sys`, `C:\hiberfil.sys`, `C:\swapfile.sys`, `C:\$Recycle.Bin`, `C:\Windows\Temp`}
	}
	return []string{"/proc", "/sys", "/dev", "/run", "/tmp", "/mnt", "/media", "/lost+found", "/var/cache", "/swapfile"}
}

// Backup snapshots paths. Windows uses VSS so open files are consistent.
func (r *Restic) Backup(ctx context.Context, paths, excludes, tags []string) (*BackupResult, error) {
	args := []string{"backup", "--json", "--one-file-system"}
	if runtime.GOOS == "windows" {
		args = append(args, "--use-fs-snapshot")
	}
	for _, e := range append(DefaultExcludes(), excludes...) {
		args = append(args, "--exclude", e)
	}
	for _, t := range tags {
		args = append(args, "--tag", t)
	}
	out, err := r.stream(ctx, append(args, paths...)...)
	if err != nil {
		return nil, err
	}
	return parseSummary(out)
}

// stream runs a --json restic command, forwarding status lines to OnStatus
// as they arrive and returning every other line (summary, errors).
func (r *Restic) stream(ctx context.Context, args ...string) ([]byte, error) {
	c := r.cmd(ctx, args...)
	errb := newTail(64 << 10)
	c.Stderr = errb
	pipe, err := c.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := c.Start(); err != nil {
		return nil, err
	}
	keep := newTail(1 << 20)
	sc := bufio.NewScanner(pipe)
	sc.Buffer(make([]byte, 64*1024), 4<<20)
	for sc.Scan() {
		line := sc.Bytes()
		var probe struct {
			MessageType string `json:"message_type"`
		}
		if json.Unmarshal(line, &probe) == nil && probe.MessageType == "status" {
			if r.OnStatus != nil {
				var st Status
				if json.Unmarshal(line, &st) == nil {
					r.OnStatus(st)
				}
			}
			continue
		}
		keep.Write(append(line, '\n'))
	}
	if err := c.Wait(); err != nil {
		return nil, fmt.Errorf("restic %s: %w: %s", args[0], err, bytes.TrimSpace(errb.Bytes()))
	}
	return keep.Bytes(), nil
}

// Version returns restic's version line (used by the config check).
func (r *Restic) Version(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, r.Binary, "version").Output()
	return string(bytes.TrimSpace(out)), err
}

// parseSummary finds restic's final "summary" JSON line.
func parseSummary(out []byte) (*BackupResult, error) {
	lines := bytes.Split(bytes.TrimSpace(out), []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		var probe struct {
			MessageType string `json:"message_type"`
		}
		if json.Unmarshal(lines[i], &probe) == nil && probe.MessageType == "summary" {
			var res BackupResult
			if err := json.Unmarshal(lines[i], &res); err != nil {
				return nil, err
			}
			return &res, nil
		}
	}
	return nil, fmt.Errorf("restic produced no summary")
}

// Snapshots lists restore points, newest last.
func (r *Restic) Snapshots(ctx context.Context) ([]Snapshot, error) {
	out, err := r.run(ctx, "snapshots", "--json")
	if err != nil {
		return nil, err
	}
	var s []Snapshot
	return s, json.Unmarshal(out, &s)
}

// Forget applies a GFS retention policy and prunes unreferenced data.
func (r *Restic) Forget(ctx context.Context, daily, weekly, monthly int) error {
	_, err := r.run(ctx, "forget", "--prune",
		"--keep-daily", strconv.Itoa(daily),
		"--keep-weekly", strconv.Itoa(weekly),
		"--keep-monthly", strconv.Itoa(monthly))
	return err
}

// Check verifies a random subset of the stored data.
func (r *Restic) Check(ctx context.Context, subsetPercent int) error {
	_, err := r.run(ctx, "check", "--read-data-subset", strconv.Itoa(subsetPercent)+"%")
	return err
}

// Restore writes a snapshot (or parts of it) into target.
// Restoring into a side-by-side folder is the safe default.
func (r *Restic) Restore(ctx context.Context, snapshotID, target string, include, exclude []string) error {
	args := []string{"restore", snapshotID, "--target", target, "--json"}
	if r.Overwrite != "" {
		args = append(args, "--overwrite", r.Overwrite)
	}
	for _, i := range include {
		args = append(args, "--include", i)
	}
	for _, e := range exclude {
		args = append(args, "--exclude", e)
	}
	_, err := r.stream(ctx, args...)
	return err
}

// Node is one entry of a directory listing.
type Node struct {
	Name  string    `json:"name"`
	Type  string    `json:"type"` // file, dir, symlink
	Path  string    `json:"path"`
	Size  int64     `json:"size"`
	MTime time.Time `json:"mtime"`
}

// List returns the direct children of dir in a snapshot.
func (r *Restic) List(ctx context.Context, snapshotID, dir string) ([]Node, error) {
	if dir == "" {
		dir = "/"
	}
	out, err := r.run(ctx, "ls", "--json", snapshotID, dir)
	if err != nil {
		return nil, err
	}
	return parseLs(out, dir), nil
}

func parseLs(out []byte, dir string) []Node {
	dir = strings.TrimSuffix(dir, "/")
	var nodes []Node
	for _, line := range bytes.Split(out, []byte("\n")) {
		var n struct {
			Node
			StructType string `json:"struct_type"`
		}
		if json.Unmarshal(line, &n) != nil || n.StructType != "node" {
			continue
		}
		parent := n.Path[:strings.LastIndex(n.Path, "/")]
		if parent == dir {
			nodes = append(nodes, n.Node)
		}
	}
	return nodes
}
