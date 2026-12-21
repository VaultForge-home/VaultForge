package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/VaultForge-home/vaultforge/internal/update"
)

// Version is set at build time: -ldflags "-X main.Version=v0.2.0".
var Version = "dev"

// DesktopAsset is the release file the app updates itself from.
const DesktopAsset = "VaultForge.exe"

// AppUpdate is shown on the Updates page.
type AppUpdate struct {
	Current string `json:"current"`
	Latest  string `json:"latest,omitempty"`
	Ready   bool   `json:"ready"` // downloaded and verified, installs on close
	Error   string `json:"error,omitempty"`
}

type selfUpdater struct {
	mu      sync.Mutex
	state   AppUpdate
	pending string // verified download waiting to be swapped in
	client  *update.Client
}

func newSelfUpdater() *selfUpdater {
	return &selfUpdater{state: AppUpdate{Current: Version}, client: &update.Client{}}
}

func exeFile() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		return r
	}
	return exe
}

// start removes the previous version and checks for updates every 6 hours.
func (s *selfUpdater) start(ctx context.Context) {
	if runtime.GOOS != "windows" {
		return
	}
	_ = os.Remove(exeFile() + ".old")
	go func() {
		for {
			s.check(ctx)
			select {
			case <-ctx.Done():
				return
			case <-time.After(6 * time.Hour):
			}
		}
	}()
}

func (s *selfUpdater) check(ctx context.Context) {
	set := func(f func(*AppUpdate)) { s.mu.Lock(); f(&s.state); s.mu.Unlock() }
	rel, err := s.client.Latest(ctx, false)
	if err != nil {
		set(func(a *AppUpdate) { a.Error = err.Error() })
		return
	}
	set(func(a *AppUpdate) { a.Latest, a.Error = rel.Tag, "" })
	s.mu.Lock()
	already := s.pending != "" || !update.Newer(rel.Tag, Version)
	s.mu.Unlock()
	if already {
		return
	}
	m, err := s.client.Manifest(ctx, rel.Tag)
	if err == nil {
		var p string
		if p, err = s.client.Download(ctx, m, DesktopAsset, filepath.Dir(exeFile())); err == nil {
			s.mu.Lock()
			s.pending = p
			s.state.Ready = true
			s.mu.Unlock()
			return
		}
	}
	set(func(a *AppUpdate) { a.Error = err.Error() })
}

// install swaps in the pending version. Returns false if there was none.
func (s *selfUpdater) install() bool {
	s.mu.Lock()
	p := s.pending
	s.pending = ""
	s.mu.Unlock()
	if p == "" {
		return false
	}
	return update.Swap(exeFile(), p) == nil
}

// AppUpdateStatus is bound to the frontend.
func (a *App) AppUpdateStatus() AppUpdate {
	a.upd.mu.Lock()
	defer a.upd.mu.Unlock()
	return a.upd.state
}

// CheckAppUpdate checks GitHub now.
func (a *App) CheckAppUpdate() AppUpdate {
	a.upd.check(a.ctx)
	return a.AppUpdateStatus()
}

// RestartAndUpdate installs the downloaded version and relaunches.
func (a *App) RestartAndUpdate() error {
	if !a.upd.install() {
		return nil
	}
	if err := exec.Command(exeFile()).Start(); err != nil {
		return err
	}
	wruntime.Quit(a.ctx)
	return nil
}
