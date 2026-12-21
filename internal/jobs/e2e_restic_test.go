package jobs

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/VaultForge-home/vaultforge/internal/config"
)

func TestE2EResticBackupBrowseRestore(t *testing.T) {
	if _, err := exec.LookPath("restic"); err != nil {
		t.Skip("restic not installed")
	}
	// Not under /tmp: the agent never backs up /tmp.
	root, err := os.MkdirTemp(".", "e2e-")
	if err != nil {
		t.Fatal(err)
	}
	root, _ = filepath.Abs(root)
	defer os.RemoveAll(root)
	data := filepath.Join(root, "data")
	os.MkdirAll(filepath.Join(data, "etc", "ssh"), 0o755)
	os.WriteFile(filepath.Join(data, "etc", "hostname"), []byte("game-vps\n"), 0o644)
	os.WriteFile(filepath.Join(data, "etc", "ssh", "sshd_config"), []byte("Port 22\n"), 0o644)
	pw := filepath.Join(root, "pw")
	os.WriteFile(pw, []byte("0123456789abcdef0123"), 0o600)
	cfg := &config.Config{ServerName: "game-vps", DataDir: filepath.Join(root, "state"),
		Local:  config.LocalRepo{Path: filepath.Join(root, "repo")},
		Restic: config.ResticSettings{Binary: "restic", PasswordFile: pw},
		Jobs:   []config.Job{{ID: "nightly-files", Kind: config.KindFiles, Paths: []string{data}}}}
	var run Run
	r := NewRunner(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	run, err = r.RunJob(context.Background(), "nightly-files")
	if err != nil || run.Status != Succeeded {
		t.Fatalf("backup: %v %+v", err, run)
	}
	t.Log("backup:", run.Message)
	nodes, err := r.Restic().List(context.Background(), "latest", data+"/etc")
	if err != nil || len(nodes) != 2 {
		t.Fatalf("browse: %v %+v", err, nodes)
	}
	res, err := r.Restore(context.Background(), RestoreRequest{Source: "local", Kind: "files", Mode: "download", Paths: []string{data + "/etc/hostname"}})
	if err != nil || res.Status != Succeeded {
		t.Fatalf("restore: %v %+v", err, res)
	}
	t.Log("restore:", res.Message)
	res, err = r.Restore(context.Background(), RestoreRequest{Source: "local", Kind: "files", Mode: "side", Paths: []string{data + "/etc"}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(res.Message[len("restored to "):], data, "etc", "ssh", "sshd_config"))
	if err != nil || string(b) != "Port 22\n" {
		t.Fatalf("side restore content: %v %q", err, b)
	}
}
