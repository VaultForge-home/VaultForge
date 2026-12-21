package jobs

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/VaultForge-home/vaultforge/internal/config"
)

func TestRawImageJob(t *testing.T) {
	root := t.TempDir()
	disk := filepath.Join(root, "disk.bin")
	data := make([]byte, 6<<20)
	copy(data, "boot sector")
	os.WriteFile(disk, data, 0o600)

	cfg := &config.Config{
		ServerName: "test-srv",
		DataDir:    filepath.Join(root, "state"),
		Local:      config.LocalRepo{Path: filepath.Join(root, "repo")},
		Jobs:       []config.Job{{ID: "block", Kind: config.KindImage, Device: disk, Format: "raw", ImageMode: "skip-zero", KeepImages: 1}},
	}
	r := NewRunner(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))

	for i := 0; i < 2; i++ {
		run, err := r.RunJob(context.Background(), "block")
		if err != nil {
			t.Fatal(err)
		}
		if run.Status != Succeeded || run.Copies[0] != "local" {
			t.Fatalf("run %+v", run)
		}
	}
	imgs, _ := os.ReadDir(filepath.Join(cfg.Local.Path, "test-srv", "images"))
	if len(imgs) != 1 {
		t.Fatalf("keep_images=1 but found %d images", len(imgs))
	}
	got, _ := os.ReadFile(filepath.Join(cfg.Local.Path, "test-srv", "images", imgs[0].Name()))
	if string(got[:11]) != "boot sector" || len(got) != len(data) {
		t.Fatal("image content wrong")
	}
	if h := r.History(0); len(h) != 2 {
		t.Fatalf("history has %d runs", len(h))
	}
	// history survives a restart
	if h := NewRunner(cfg, r.Log).History(0); len(h) != 2 {
		t.Fatalf("reloaded history has %d runs", len(h))
	}
}

func TestPruneImages(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"s-j-20260101-000000.qcow2", "s-j-20260102-000000.qcow2", "s-j-20260103-000000.qcow2", "s-other-20260101-000000.qcow2"} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o600)
	}
	pruneImages(dir, "s-j-", 2)
	if _, err := os.Stat(filepath.Join(dir, "s-j-20260101-000000.qcow2")); !os.IsNotExist(err) {
		t.Fatal("oldest image not pruned")
	}
	if _, err := os.Stat(filepath.Join(dir, "s-other-20260101-000000.qcow2")); err != nil {
		t.Fatal("pruned another job's image")
	}
}
