package update

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Settings control automatic agent updates (the `update:` config section).
type Settings struct {
	Enabled bool
	Channel string // "stable" (waits StableDelay after a release) or "canary"
	Window  string // "04:00-06:00" local time; empty = any time
	Beta    bool
}

// StableDelay is how long stable servers wait after a release is published,
// so a canary server can run it first.
const StableDelay = 24 * time.Hour

// AgentAsset is the release file name for this platform's agent.
func AgentAsset() string {
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	return fmt.Sprintf("vaultforge-agent-%s-%s%s", runtime.GOOS, runtime.GOARCH, ext)
}

// Status is reported over the API.
type Status struct {
	Current   string    `json:"current"`
	Latest    string    `json:"latest,omitempty"`
	Channel   string    `json:"channel"`
	Enabled   bool      `json:"enabled"`
	LastCheck time.Time `json:"last_check,omitempty"`
	LastError string    `json:"last_error,omitempty"`
	Pending   string    `json:"pending,omitempty"` // waiting for window / stable delay
}

// AgentUpdater keeps one agent up to date.
type AgentUpdater struct {
	Settings   Settings
	Version    string
	ConfigPath string
	Log        *slog.Logger
	Client     *Client
	// Busy reports whether a backup or restore is running; updates wait.
	Busy func() bool
	// Restart is called after a successful swap (the service manager
	// starts the new binary). Defaults to os.Exit(1).
	Restart func()
	Now     func() time.Time

	mu     sync.Mutex
	status Status
}

// Status returns the last known update state.
func (u *AgentUpdater) Status() Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	s := u.status
	s.Current, s.Channel, s.Enabled = u.Version, u.Settings.Channel, u.Settings.Enabled
	return s
}

func (u *AgentUpdater) now() time.Time {
	if u.Now != nil {
		return u.Now()
	}
	return time.Now()
}

// InWindow reports whether t falls inside a "HH:MM-HH:MM" window.
func InWindow(window string, t time.Time) bool {
	if window == "" {
		return true
	}
	a, b, ok := strings.Cut(window, "-")
	if !ok {
		return true
	}
	start, err1 := time.Parse("15:04", strings.TrimSpace(a))
	end, err2 := time.Parse("15:04", strings.TrimSpace(b))
	if err1 != nil || err2 != nil {
		return true
	}
	m := t.Hour()*60 + t.Minute()
	s, e := start.Hour()*60+start.Minute(), end.Hour()*60+end.Minute()
	if s <= e {
		return m >= s && m < e
	}
	return m >= s || m < e // window crosses midnight
}

// Run checks every 30 minutes until ctx ends.
func (u *AgentUpdater) Run(ctx context.Context) {
	if !u.Settings.Enabled {
		u.Log.Info("automatic updates are off")
		return
	}
	t := time.NewTicker(30 * time.Minute)
	defer t.Stop()
	for {
		if InWindow(u.Settings.Window, u.now()) && (u.Busy == nil || !u.Busy()) {
			if err := u.Check(ctx, false); err != nil {
				u.Log.Warn("update check failed", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Check looks for a newer release and installs it. force skips the stable
// delay (used by "Update now" in the app).
func (u *AgentUpdater) Check(ctx context.Context, force bool) error {
	err := u.check(ctx, force)
	u.mu.Lock()
	u.status.LastCheck = u.now()
	u.status.LastError = ""
	if err != nil {
		u.status.LastError = err.Error()
	}
	u.mu.Unlock()
	return err
}

func (u *AgentUpdater) check(ctx context.Context, force bool) error {
	rel, err := u.Client.Latest(ctx, u.Settings.Beta)
	if err != nil {
		return err
	}
	u.mu.Lock()
	u.status.Latest, u.status.Pending = rel.Tag, ""
	u.mu.Unlock()
	if !Newer(rel.Tag, u.Version) {
		return nil
	}
	if !force && u.Settings.Channel != "canary" {
		if wait := StableDelay - u.now().Sub(rel.PublishedAt); wait > 0 {
			u.mu.Lock()
			u.status.Pending = fmt.Sprintf("%s installs in %s (stable channel waits for canary servers)", rel.Tag, wait.Round(time.Hour))
			u.mu.Unlock()
			return nil
		}
	}
	if u.Busy != nil && u.Busy() {
		return fmt.Errorf("a job is running; update postponed")
	}
	return u.install(ctx, rel.Tag)
}

func (u *AgentUpdater) install(ctx context.Context, tag string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	m, err := u.Client.Manifest(ctx, tag)
	if err != nil {
		return err
	}
	u.Log.Info("downloading update", "version", tag)
	newFile, err := u.Client.Download(ctx, m, AgentAsset(), filepath.Dir(exe))
	if err != nil {
		return err
	}
	// Prove the new binary starts and reads this config before switching.
	sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(sctx, newFile, "-config", u.ConfigPath, "selftest").CombinedOutput(); err != nil {
		os.Remove(newFile)
		return fmt.Errorf("new version %s failed its self-test, keeping %s: %v: %s", tag, u.Version, err, strings.TrimSpace(string(out)))
	}
	if err := Swap(exe, newFile); err != nil {
		os.Remove(newFile)
		return err
	}
	u.Log.Info("updated; restarting into the new version", "from", u.Version, "to", tag)
	if u.Restart != nil {
		u.Restart()
	} else {
		os.Exit(1) // systemd / Windows service recovery restarts us
	}
	return nil
}
