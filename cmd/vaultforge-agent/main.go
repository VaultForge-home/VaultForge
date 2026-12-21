// Command vaultforge-agent is the backup service that runs on each server.
//
// It runs as a systemd service on Linux and a Windows service on Windows:
//
//	vaultforge-agent install   # register the service (run as root/Administrator)
//	vaultforge-agent start
//	vaultforge-agent run       # run in the foreground (debugging)
//	vaultforge-agent check     # test the config without changing anything
//	vaultforge-agent backup <job-id>
//	vaultforge-agent update    # install the newest release now
//	vaultforge-agent rollback  # go back to the previous version
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/kardianos/service"

	"github.com/VaultForge-home/vaultforge/internal/api"
	"github.com/VaultForge-home/vaultforge/internal/check"
	"github.com/VaultForge-home/vaultforge/internal/config"
	"github.com/VaultForge-home/vaultforge/internal/jobs"
	"github.com/VaultForge-home/vaultforge/internal/recovery"
	"github.com/VaultForge-home/vaultforge/internal/scheduler"
	"github.com/VaultForge-home/vaultforge/internal/update"
)

func defaultConfigPath() string {
	if runtime.GOOS == "windows" {
		return `C:\ProgramData\VaultForge\vaultforge.yaml`
	}
	return "/etc/vaultforge/vaultforge.yaml"
}

type program struct {
	cfgPath string
	log     *slog.Logger
	cancel  context.CancelFunc
	srv     *http.Server
}

func newUpdater(cfg *config.Config, cfgPath string, runner *jobs.Runner, log *slog.Logger) *update.AgentUpdater {
	return &update.AgentUpdater{
		Settings:   update.Settings{Enabled: cfg.Update.IsEnabled(), Channel: cfg.Update.Channel, Window: cfg.Update.Window, Beta: cfg.Update.Beta},
		Version:    api.Version,
		ConfigPath: cfgPath,
		Log:        log,
		Client:     &update.Client{},
		Busy:       runner.Busy,
	}
}

func (p *program) Start(service.Service) error {
	cfg, err := config.Load(p.cfgPath)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel

	runner := jobs.NewRunner(cfg, p.log)
	sched, err := scheduler.Start(ctx, runner, p.log)
	if err != nil {
		cancel()
		return err
	}
	upd := newUpdater(cfg, p.cfgPath, runner, p.log)
	go upd.Run(ctx)

	a := &api.Server{Runner: runner, Log: p.log, NextRuns: sched.Next, Updater: upd, ConfigPath: p.cfgPath}
	p.srv = &http.Server{Addr: cfg.API.Listen, Handler: a.Handler(), ReadHeaderTimeout: 10 * time.Second}

	go func() {
		var err error
		if cfg.API.Insecure {
			p.log.Warn("API running WITHOUT TLS; only use this for local development", "listen", cfg.API.Listen)
			err = p.srv.ListenAndServe()
		} else {
			tlsCfg, terr := api.TLSConfig(cfg.API.CertFile, cfg.API.KeyFile, cfg.API.ClientCA)
			if terr != nil {
				p.log.Error("TLS setup failed", "err", terr)
				return
			}
			p.srv.TLSConfig = tlsCfg
			err = p.srv.ListenAndServeTLS("", "")
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			p.log.Error("API server stopped", "err", err)
		}
	}()
	p.log.Info("VaultForge agent started", "server", cfg.ServerName, "api", cfg.API.Listen, "version", api.Version)
	return nil
}

func (p *program) Stop(service.Service) error {
	if p.cancel != nil {
		p.cancel()
	}
	if p.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return p.srv.Shutdown(ctx)
	}
	return nil
}

// selftest is run by the updater on a freshly downloaded binary before it
// replaces the running one: it must start, read the config and find restic.
func selftest(cfgPath string) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	if _, err := exec.LookPath(cfg.Restic.Binary); err != nil {
		return fmt.Errorf("restic not found at %s", cfg.Restic.Binary)
	}
	fmt.Println("selftest OK", api.Version)
	return nil
}

// dependencies orders the systemd unit after the network and NetBird, so the
// API can bind to the NetBird address. Windows takes service names instead.
func dependencies() []string {
	if runtime.GOOS != "linux" {
		return nil
	}
	return []string{"After=network-online.target netbird.service", "Wants=network-online.target"}
}

func exePath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		return r
	}
	return exe
}

func main() {
	cfgPath := flag.String("config", defaultConfigPath(), "path to vaultforge.yaml")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: vaultforge-agent [-config file] install|uninstall|start|stop|restart|run|check|backup <job>|update|rollback|selftest|version\n")
	}
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	prg := &program{cfgPath: *cfgPath, log: log}
	svc, err := service.New(prg, &service.Config{
		Name:         "vaultforge-agent",
		DisplayName:  "VaultForge Backup Agent",
		Description:  "Backs up this machine to local storage and S3-compatible targets.",
		Arguments:    []string{"-config", *cfgPath},
		Dependencies: dependencies(),
		Option: service.KeyValue{
			"Restart":                "always", // systemd: come back after a self-update
			"OnFailure":              "restart",
			"OnFailureDelayDuration": "5s",
			"OnFailureResetPeriod":   60,
		},
	})
	if err != nil {
		log.Error("service setup", "err", err)
		os.Exit(1)
	}

	fail := func(what string, err error) {
		log.Error(what, "err", err)
		os.Exit(1)
	}

	switch cmd := flag.Arg(0); cmd {
	case "", "run":
		if err := svc.Run(); err != nil {
			fail("agent stopped", err)
		}
	case "install", "uninstall", "start", "stop", "restart":
		if err := service.Control(svc, cmd); err != nil {
			fail(cmd, err)
		}
		fmt.Println("service", cmd, "OK")
	case "backup":
		cfg, err := config.Load(*cfgPath)
		if err != nil {
			fail("config", err)
		}
		run, err := jobs.NewRunner(cfg, log).RunJob(context.Background(), flag.Arg(1))
		if err != nil {
			fail("backup failed", err)
		}
		fmt.Printf("%s: %s (copies: %v)\n", run.Status, run.Message, run.Copies)
	case "check":
		rs := check.Run(context.Background(), *cfgPath, check.Options{})
		for _, r := range rs {
			mark := "✓"
			if !r.OK {
				mark = "✗"
			} else if r.Warn {
				mark = "!"
			}
			fmt.Printf(" %s %-22s %s\n", mark, r.Name, r.Detail)
		}
		if n := check.Failed(rs); n > 0 {
			fmt.Printf("\n%d problem(s). Fix them before restarting the service.\n", n)
			os.Exit(1)
		}
		fmt.Println("\nAll good. Safe to run: systemctl restart vaultforge-agent")
	case "selftest":
		if err := selftest(*cfgPath); err != nil {
			fail("selftest", err)
		}
	case "update":
		cfg, err := config.Load(*cfgPath)
		if err != nil {
			fail("config", err)
		}
		u := newUpdater(cfg, *cfgPath, jobs.NewRunner(cfg, log), log)
		u.Restart = func() {
			fmt.Println("Updated. Restarting the service…")
			_ = service.Control(svc, "restart")
			os.Exit(0)
		}
		if err := u.Check(context.Background(), true); err != nil {
			fail("update", err)
		}
		fmt.Println("Already up to date:", api.Version)
	case "rollback":
		if err := update.Rollback(exePath()); err != nil {
			fail("rollback", err)
		}
		fmt.Println("Rolled back. Restarting the service…")
		_ = service.Control(svc, "restart")
	case "recovery":
		// Run by the recovery ISO on tty1.
		con := &recovery.Console{Out: os.Stdout, In: os.Stdin, Version: api.Version, Restic: "/usr/bin/restic"}
		if err := con.Run(context.Background()); err != nil {
			fmt.Println("\nRecovery console stopped:", err)
			fmt.Println("Press Ctrl+Alt+F2 for a shell (user root, no password on the live system).")
			select {}
		}
	case "emit-empty-slot":
		// Used by iso/build.sh to bake the empty recovery slot into the ISO.
		os.Stdout.Write(recovery.EmptySlot())
	case "version":
		fmt.Println(api.Version)
	default:
		flag.Usage()
		os.Exit(2)
	}
}
