// Package api is the agent's management API, used by the desktop app.
//
// It is plain JSON over HTTPS with mutual TLS: the agent only accepts
// clients whose certificate is signed by the configured client CA, and it
// should only listen on a private address (NetBird / LAN), never 0.0.0.0
// on a public interface.
package api

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"time"

	"github.com/VaultForge-home/vaultforge/internal/config"
	"github.com/VaultForge-home/vaultforge/internal/engine/block"
	"github.com/VaultForge-home/vaultforge/internal/engine/files"
	"github.com/VaultForge-home/vaultforge/internal/jobs"
	"github.com/VaultForge-home/vaultforge/internal/update"
)

// Version is set at build time with -ldflags.
var Version = "dev"

// Server serves the API.
type Server struct {
	Runner *jobs.Runner
	Log    *slog.Logger
	// NextRuns reports upcoming scheduled runs (from the scheduler).
	NextRuns func() map[string]time.Time
	// ConfigPath lets the app change the agent's own config (image job).
	ConfigPath string
	// Restart is called after the config changed; the service manager
	// starts the agent again. Defaults to os.Exit(1).
	Restart func()
	// Updater is optional; nil disables the update endpoints.
	Updater *update.AgentUpdater
	started time.Time
}

// Status is GET /v1/status.
type Status struct {
	Server  string      `json:"server"`
	Version string      `json:"version"`
	OS      string      `json:"os"`
	Uptime  string      `json:"uptime"`
	Jobs    []JobStatus `json:"jobs"`
	Targets []string    `json:"targets"`
	// Tasks are restores and VM exports started from the app.
	Tasks map[string]TaskStatus `json:"tasks"`
}

// TaskStatus is a restore or export: running now, and the last result.
type TaskStatus struct {
	Running  bool           `json:"running"`
	Progress *jobs.Progress `json:"progress,omitempty"`
	Last     *jobs.Run      `json:"last,omitempty"`
}

// JobStatus is one job in the status response.
type JobStatus struct {
	ID       string         `json:"id"`
	Kind     string         `json:"kind"`
	Schedule string         `json:"schedule"`
	Targets  []string       `json:"targets"`
	Running  bool           `json:"running"`
	Progress *jobs.Progress `json:"progress,omitempty"`
	Next     *time.Time     `json:"next,omitempty"`
	Last     *jobs.Run      `json:"last,omitempty"`
}

// Handler builds the HTTP routes.
func (s *Server) Handler() http.Handler {
	s.started = time.Now()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/status", s.status)
	mux.HandleFunc("GET /v1/history", s.history)
	mux.HandleFunc("POST /v1/jobs/{id}/run", s.runJob)
	mux.HandleFunc("GET /v1/snapshots", s.snapshots)
	mux.HandleFunc("GET /v1/browse", s.browse)
	mux.HandleFunc("POST /v1/restore", s.restore)
	mux.HandleFunc("GET /v1/images", s.images)
	mux.HandleFunc("POST /v1/export", s.export)
	mux.HandleFunc("GET /v1/downloads/{name}", s.download)
	mux.HandleFunc("POST /v1/reboot", s.reboot)
	mux.HandleFunc("POST /v1/image-job", s.enableImageJob)
	mux.HandleFunc("GET /v1/update", s.updateStatus)
	mux.HandleFunc("POST /v1/update", s.updateNow)
	return mux
}

func (s *Server) status(w http.ResponseWriter, _ *http.Request) {
	cfg := s.Runner.Cfg
	var next map[string]time.Time
	if s.NextRuns != nil {
		next = s.NextRuns()
	}
	last := map[string]jobs.Run{}
	for _, r := range s.Runner.History(0) {
		if _, ok := last[r.JobID]; !ok {
			last[r.JobID] = r
		}
	}
	st := Status{Server: cfg.ServerName, Version: Version, OS: runtime.GOOS + "/" + runtime.GOARCH, Uptime: time.Since(s.started).Round(time.Second).String(), Tasks: map[string]TaskStatus{}}
	for _, t := range cfg.Targets {
		st.Targets = append(st.Targets, t.Name)
	}
	for _, id := range []string{jobs.RestoreID, jobs.ExportID} {
		ts := TaskStatus{Running: s.Runner.IsRunning(id), Progress: s.Runner.Progress(id)}
		if r, ok := last[id]; ok {
			ts.Last = &r
		}
		st.Tasks[id] = ts
	}
	for _, j := range cfg.Jobs {
		js := JobStatus{ID: j.ID, Kind: string(j.Kind), Schedule: j.Schedule, Targets: j.Targets, Running: s.Runner.IsRunning(j.ID), Progress: s.Runner.Progress(j.ID)}
		if t, ok := next[j.ID]; ok {
			js.Next = &t
		}
		if r, ok := last[j.ID]; ok {
			js.Last = &r
		}
		st.Jobs = append(st.Jobs, js)
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) history(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Runner.History(100))
}

// runJob starts a job in the background and returns 202 straight away;
// the app polls /v1/status to follow it.
func (s *Server) runJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.Runner.IsRunning(id) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": jobs.ErrBusy.Error()})
		return
	}
	found := false
	for _, j := range s.Runner.Cfg.Jobs {
		found = found || j.ID == id
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such job"})
		return
	}
	go func() {
		if _, err := s.Runner.RunJob(context.Background(), id); err != nil && !errors.Is(err, jobs.ErrBusy) {
			s.Log.Error("manual job failed", "job", id, "err", err)
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"started": id})
}

func (s *Server) snapshots(w http.ResponseWriter, r *http.Request) {
	rs, err := s.Runner.ResticFor(r.URL.Query().Get("source"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	snaps, err := rs.Snapshots(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, snaps)
}

func (s *Server) updateStatus(w http.ResponseWriter, _ *http.Request) {
	if s.Updater == nil {
		writeJSON(w, http.StatusOK, update.Status{Current: Version})
		return
	}
	writeJSON(w, http.StatusOK, s.Updater.Status())
}

// updateNow installs the newest release right away, skipping the
// maintenance window and the stable-channel delay ("Update now" in the app).
func (s *Server) updateNow(w http.ResponseWriter, _ *http.Request) {
	if s.Updater == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "updates not configured"})
		return
	}
	if s.Runner.Busy() {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "a job is running; try again when it finishes"})
		return
	}
	go func() {
		if err := s.Updater.Check(context.Background(), true); err != nil {
			s.Log.Warn("manual update failed", "err", err)
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "checking"})
}

func (s *Server) browse(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rs, err := s.Runner.ResticFor(q.Get("source"))
	if err == nil {
		snap := q.Get("snapshot")
		if snap == "" {
			snap = "latest"
		}
		var nodes []files.Node
		if nodes, err = rs.List(r.Context(), snap, q.Get("path")); err == nil {
			writeJSON(w, http.StatusOK, nodes)
			return
		}
	}
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
}

func (s *Server) restore(w http.ResponseWriter, r *http.Request) {
	var req jobs.RestoreRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if s.Runner.Busy() {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "a backup or restore is already running"})
		return
	}
	go func() {
		if _, err := s.Runner.Restore(context.Background(), req); err != nil {
			s.Log.Error("restore failed", "err", err)
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"started": jobs.RestoreID})
}

func (s *Server) images(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Runner.Images(context.Background()))
}

func (s *Server) export(w http.ResponseWriter, r *http.Request) {
	var req jobs.ExportRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if s.Runner.Busy() {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "a backup or restore is already running"})
		return
	}
	go func() {
		if _, err := s.Runner.Export(context.Background(), req); err != nil {
			s.Log.Error("export failed", "err", err)
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"started": jobs.ExportID})
}

// reboot restarts the server after a whole-server restore. The body must
// name the server, so a stray request cannot reboot the wrong machine.
func (s *Server) reboot(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Confirm string `json:"confirm"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	if req.Confirm != s.Runner.Cfg.ServerName {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "confirm must be the server name"})
		return
	}
	if s.Runner.Busy() {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "a job is running"})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "rebooting in 3 seconds"})
	go func() {
		time.Sleep(3 * time.Second)
		if runtime.GOOS == "windows" {
			_ = exec.Command("shutdown", "/r", "/t", "0").Run()
		} else {
			_ = exec.Command("systemctl", "reboot").Run()
		}
	}()
}

// ImageJobRequest is POST /v1/image-job.
type ImageJobRequest struct {
	Target   string `json:"target"`   // default: first target
	Schedule string `json:"schedule"` // default: Sundays 03:00
	Keep     int    `json:"keep"`     // default: 2
}

// enableImageJob adds a weekly image of the system disk, streamed to S3,
// to this agent's own config, then restarts the agent to load it.
func (s *Server) enableImageJob(w http.ResponseWriter, r *http.Request) {
	var req ImageJobRequest
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	fail := func(code int, err error) { writeJSON(w, code, map[string]string{"error": err.Error()}) }
	if s.ConfigPath == "" {
		fail(http.StatusNotImplemented, errors.New("config path unknown"))
		return
	}
	cfg, err := config.Load(s.ConfigPath)
	if err != nil {
		fail(http.StatusInternalServerError, err)
		return
	}
	for _, j := range cfg.Jobs {
		if j.Kind == config.KindImage && j.Schedule != "" {
			fail(http.StatusConflict, fmt.Errorf("job %s already makes scheduled images", j.ID))
			return
		}
	}
	if len(cfg.Targets) == 0 {
		fail(http.StatusBadRequest, errors.New("add an S3 target first: images are streamed to S3"))
		return
	}
	target := cfg.Targets[0].Name
	if req.Target != "" {
		target = req.Target
	}
	dev, size, err := block.RootDisk()
	if err != nil {
		fail(http.StatusBadRequest, err)
		return
	}
	if req.Schedule == "" {
		req.Schedule = "0 3 * * 0"
	}
	if req.Keep <= 0 {
		req.Keep = 2
	}
	cfg.Jobs = append(cfg.Jobs, config.Job{
		ID: "weekly-image", Kind: config.KindImage, Schedule: req.Schedule, Device: dev,
		ImageMode: "skip-zero", Format: "raw", Stream: true, Targets: []string{target}, KeepImages: req.Keep,
	})
	if err := config.Save(s.ConfigPath, cfg); err != nil {
		fail(http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": "weekly-image", "device": dev, "size": size, "target": target, "restarting": true})
	go func() {
		time.Sleep(time.Second)
		if s.Restart != nil {
			s.Restart()
		} else {
			os.Exit(1)
		}
	}()
}

var downloadName = regexp.MustCompile(`^[A-Za-z0-9._-]+\.(zip|ova)$`)

// download streams a restored .zip or exported .ova to the app.
func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !downloadName.MatchString(name) {
		http.Error(w, "bad name", http.StatusBadRequest)
		return
	}
	p := filepath.Join(s.Runner.RestoreDir(), name)
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	http.ServeFile(w, r, p)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// TLSConfig builds the mutual-TLS server config.
func TLSConfig(certFile, keyFile, clientCA string) (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("load server cert: %w", err)
	}
	caPEM, err := os.ReadFile(clientCA)
	if err != nil {
		return nil, fmt.Errorf("read client CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("client CA file has no certificates")
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientCAs:    pool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
	}, nil
}
