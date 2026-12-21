package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/VaultForge-home/vaultforge/internal/config"
	"github.com/VaultForge-home/vaultforge/internal/jobs"
)

func newTestServer(t *testing.T) *httptest.Server {
	cfg := &config.Config{ServerName: "srv", Local: config.LocalRepo{Path: t.TempDir()},
		Jobs: []config.Job{{ID: "nightly", Kind: config.KindFiles, Schedule: "0 2 * * *"}}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := &Server{Runner: jobs.NewRunner(cfg, log), Log: log}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func TestStatus(t *testing.T) {
	ts := newTestServer(t)
	resp, err := http.Get(ts.URL + "/v1/status")
	if err != nil {
		t.Fatal(err)
	}
	var st Status
	json.NewDecoder(resp.Body).Decode(&st)
	if st.Server != "srv" || len(st.Jobs) != 1 || st.Jobs[0].ID != "nightly" {
		t.Fatalf("status %+v", st)
	}
}

func TestRunUnknownJob(t *testing.T) {
	ts := newTestServer(t)
	resp, err := http.Post(ts.URL+"/v1/jobs/nope/run", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestEnableImageJobNeedsTarget(t *testing.T) {
	dir := t.TempDir()
	p := dir + "/vf.yaml"
	os.WriteFile(p, []byte("server_name: s\nlocal: {path: "+dir+"}\n"), 0o600)
	cfg, _ := config.Load(p)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := &Server{Runner: jobs.NewRunner(cfg, log), Log: log, ConfigPath: p, Restart: func() {}}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	resp, _ := http.Post(ts.URL+"/v1/image-job", "application/json", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 without targets", resp.StatusCode)
	}
}
