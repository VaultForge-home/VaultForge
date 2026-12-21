// Command vaultforge-agent is the backup service that runs on each server.
//
// It runs as a systemd service on Linux and a Windows service on Windows:
//
//	vaultforge-agent install   # register the service (run as root/Administrator)
//	vaultforge-agent start
//	vaultforge-agent run       # run in the foreground (debugging)
//	vaultforge-agent backup <job-id>
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"time"

	"github.com/kardianos/service"

	"github.com/VaultForge-home/vaultforge/internal/api"
	"github.com/VaultForge-home/vaultforge/internal/config"
	"github.com/VaultForge-home/vaultforge/internal/jobs"
	"github.com/VaultForge-home/vaultforge/internal/scheduler"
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
	a := &api.Server{Runner: runner, Log: p.log, NextRuns: sched.Next}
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

func main() {
	cfgPath := flag.String("config", defaultConfigPath(), "path to vaultforge.yaml")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: vaultforge-agent [-config file] install|uninstall|start|stop|run|backup <job>|version\n")
	}
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	prg := &program{cfgPath: *cfgPath, log: log}
	svc, err := service.New(prg, &service.Config{
		Name:        "vaultforge-agent",
		DisplayName: "VaultForge Backup Agent",
		Description: "Backs up this machine to local storage and S3-compatible targets.",
		Arguments:   []string{"-config", *cfgPath},
	})
	if err != nil {
		log.Error("service setup", "err", err)
		os.Exit(1)
	}

	switch cmd := flag.Arg(0); cmd {
	case "", "run":
		if err := svc.Run(); err != nil {
			log.Error("agent stopped", "err", err)
			os.Exit(1)
		}
	case "install", "uninstall", "start", "stop", "restart":
		if err := service.Control(svc, cmd); err != nil {
			log.Error(cmd, "err", err)
			os.Exit(1)
		}
		fmt.Println("service", cmd, "OK")
	case "backup":
		cfg, err := config.Load(*cfgPath)
		if err != nil {
			log.Error("config", "err", err)
			os.Exit(1)
		}
		run, err := jobs.NewRunner(cfg, log).RunJob(context.Background(), flag.Arg(1))
		if err != nil {
			log.Error("backup failed", "err", err)
			os.Exit(1)
		}
		fmt.Printf("%s: %s (copies: %v)\n", run.Status, run.Message, run.Copies)
	case "version":
		fmt.Println(api.Version)
	default:
		flag.Usage()
		os.Exit(2)
	}
}
