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
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"time"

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
	st := Status{Server: cfg.ServerName, Version: Version, OS: runtime.GOOS + "/" + runtime.GOARCH, Uptime: time.Since(s.started).Round(time.Second).String()}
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
	snaps, err := s.Runner.Restic().Snapshots(r.Context())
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
