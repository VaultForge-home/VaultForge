package jobs

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/VaultForge-home/vaultforge/internal/config"
)

func TestValidateRestore(t *testing.T) {
	cases := []struct {
		req RestoreRequest
		ok  bool
	}{
		{RestoreRequest{Kind: "files", Paths: []string{"/etc"}, Mode: "side"}, true},
		{RestoreRequest{Kind: "files", Paths: []string{"etc"}, Mode: "side"}, false},
		{RestoreRequest{Kind: "files", Paths: []string{"/a/../etc"}, Mode: "side"}, false},
		{RestoreRequest{Kind: "files", Mode: "side"}, false},
		{RestoreRequest{Kind: "server", Confirm: "game-vps"}, true},
		{RestoreRequest{Kind: "server", Confirm: "yes"}, false},
	}
	for _, c := range cases {
		if err := validateRestore("game-vps", c.req); (err == nil) != c.ok {
			t.Errorf("%+v: err=%v", c.req, err)
		}
	}
}

func TestRemoteRestic(t *testing.T) {
	cfg := &config.Config{Restic: config.ResticSettings{Binary: "restic", PasswordFile: "/pw"}}
	rs := RemoteRestic(cfg, config.S3Target{Name: "rustfs", Endpoint: "100.71.103.57:9000", Bucket: "vaultforge", AccessKey: "a", SecretKey: "s"}, "game-vps")
	if rs.Repo != "s3:http://100.71.103.57:9000/vaultforge/game-vps/files" {
		t.Fatalf("repo %s", rs.Repo)
	}
	if !strings.Contains(strings.Join(rs.Env, " "), "AWS_SECRET_ACCESS_KEY=s") {
		t.Fatal("credentials missing")
	}
}

func TestSystemExcludesKeepData(t *testing.T) {
	for _, must := range []string{"/boot", "/etc/fstab", "/var/lib/netbird", "/etc/vaultforge"} {
		found := false
		for _, e := range SystemExcludes {
			found = found || e == must
		}
		if !found {
			t.Errorf("%s must never be restored over a server", must)
		}
	}
	for _, e := range SystemExcludes {
		if e == "/etc" || e == "/home" || e == "/var/lib/docker" {
			t.Errorf("%s holds data and must be restored", e)
		}
	}
}

func TestZipDir(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "etc", "ssh"), 0o755)
	os.WriteFile(filepath.Join(dir, "etc", "hostname"), []byte("game"), 0o644)
	os.WriteFile(filepath.Join(dir, "etc", "ssh", "x"), []byte("y"), 0o644)
	out := filepath.Join(t.TempDir(), "r.zip")
	if err := zipDir(dir, out); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	if strings.Join(names, ",") != "etc/hostname,etc/ssh/x" {
		t.Fatalf("zip entries %v", names)
	}
}
