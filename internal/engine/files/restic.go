// Package files takes incremental, deduplicated, encrypted file snapshots.
//
// It drives restic (https://restic.net) against the local repository.
// restic gives us content-defined chunking, dedup, AES-256 encryption and
// integrity checks that have years of real-world testing; VaultForge adds
// scheduling, hooks, multi-target replication and the desktop app on top.
package files

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

// Restic runs restic commands against one repository.
type Restic struct {
	Binary       string
	Repo         string // local path of the repository
	PasswordFile string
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
	c.Env = append(os.Environ(), "RESTIC_PASSWORD_FILE="+r.PasswordFile)
	return c
}

func (r *Restic) run(ctx context.Context, args ...string) ([]byte, error) {
	var out, errb bytes.Buffer
	c := r.cmd(ctx, args...)
	c.Stdout, c.Stderr = &out, &errb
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
	out, err := r.run(ctx, append(args, paths...)...)
	if err != nil {
		return nil, err
	}
	return parseSummary(out)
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
func (r *Restic) Restore(ctx context.Context, snapshotID, target string, include []string) error {
	args := []string{"restore", snapshotID, "--target", target}
	for _, i := range include {
		args = append(args, "--include", i)
	}
	_, err := r.run(ctx, args...)
	return err
}
