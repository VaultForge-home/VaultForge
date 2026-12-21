// Package check validates an agent's configuration and environment without
// changing anything: `vaultforge-agent check` and the updater's self-test.
package check

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/VaultForge-home/vaultforge/internal/api"
	"github.com/VaultForge-home/vaultforge/internal/config"
	"github.com/VaultForge-home/vaultforge/internal/engine/files"
	"github.com/VaultForge-home/vaultforge/internal/storage"
)

// Result is one checked item.
type Result struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
	// Warn marks a problem that does not stop backups from working.
	Warn bool `json:"warn,omitempty"`
}

// Options let tests skip network checks.
type Options struct {
	SkipTargets bool
}

// Run loads the config at path and checks everything it refers to.
func Run(ctx context.Context, path string, opt Options) []Result {
	var out []Result
	add := func(name string, err error, okDetail string) {
		if err != nil {
			out = append(out, Result{Name: name, Detail: err.Error()})
			return
		}
		out = append(out, Result{Name: name, OK: true, Detail: okDetail})
	}

	cfg, err := config.Load(path)
	add("Config file", err, path)
	if err != nil {
		return out
	}

	r := &files.Restic{Binary: cfg.Restic.Binary}
	v, err := r.Version(ctx)
	add("restic", err, v)

	if cfg.Restic.PasswordFile == "" {
		add("Encryption key file", fmt.Errorf("restic.password_file is not set"), "")
	} else if b, err := os.ReadFile(cfg.Restic.PasswordFile); err != nil {
		add("Encryption key file", err, "")
	} else if len(b) < 16 {
		add("Encryption key file", fmt.Errorf("%s is shorter than 16 characters", cfg.Restic.PasswordFile), "")
	} else {
		add("Encryption key file", nil, cfg.Restic.PasswordFile)
	}

	add("Local repository", writable(cfg.Local.Path), cfg.Local.Path)
	if cfg.DataDir != "" {
		add("Data folder", writable(cfg.DataDir), cfg.DataDir)
	}

	if cfg.API.Insecure {
		out = append(out, Result{Name: "API certificates", OK: true, Warn: true, Detail: "TLS is OFF (api.insecure: true)"})
	} else {
		_, err := api.TLSConfig(cfg.API.CertFile, cfg.API.KeyFile, cfg.API.ClientCA)
		add("API certificates", err, cfg.API.CertFile)
	}

	needQemu := false
	for _, j := range cfg.Jobs {
		name := "Job " + j.ID
		if j.Schedule != "" {
			if _, err := cron.ParseStandard(j.Schedule); err != nil {
				add(name, fmt.Errorf("schedule %q: %v", j.Schedule, err), "")
				continue
			}
		}
		detail := "manual only"
		if j.Schedule != "" {
			detail = "cron " + j.Schedule
		}
		if j.Kind == config.KindImage {
			f, err := os.Open(j.Device)
			if err != nil {
				add(name, fmt.Errorf("cannot read %s: %v", j.Device, err), "")
				continue
			}
			f.Close()
			if j.Format != "raw" {
				needQemu = true
			}
		}
		add(name, nil, detail)
	}
	if needQemu {
		p, err := exec.LookPath("qemu-img")
		add("qemu-img", err, p)
	}

	if !opt.SkipTargets {
		for _, t := range cfg.Targets {
			tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			b, err := storage.NewS3(t)
			if err == nil {
				err = b.TestBucket(tctx)
			}
			cancel()
			add("Target "+t.Name, err, t.Endpoint+"/"+t.Bucket)
		}
	}
	return out
}

func writable(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".vf-check-*")
	if err != nil {
		return err
	}
	name := f.Name()
	f.Close()
	return os.Remove(filepath.Clean(name))
}

// Failed counts results that are not OK.
func Failed(rs []Result) int {
	n := 0
	for _, r := range rs {
		if !r.OK {
			n++
		}
	}
	return n
}
