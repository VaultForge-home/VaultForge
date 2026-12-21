package config

import (
	"os"
	"testing"
)

const sample = `
server_name: mail-vps
local:
  path: /var/backups/vaultforge
targets:
  - name: minio
    endpoint: minio.hardy.internal:9000
    bucket: vaultforge
  - name: r2
    endpoint: ACCOUNT.r2.cloudflarestorage.com
    use_ssl: true
    bucket: hardy-backups
    no_delete: true
jobs:
  - id: nightly-files
    kind: files
    schedule: "0 2 * * *"
    targets: [minio, r2]
  - id: weekly-image
    kind: image
    schedule: "0 3 * * 0"
    device: /dev/vda
  - id: manual-block
    kind: image
    device: /dev/vda
    image_mode: every-sector
    format: vmdk
`

func TestParseDefaults(t *testing.T) {
	c, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if c.API.Listen != "127.0.0.1:7420" {
		t.Errorf("listen default = %q", c.API.Listen)
	}
	if got := c.Jobs[0].Paths; len(got) != 1 || got[0] != "/" {
		t.Errorf("files job default paths = %v", got)
	}
	img := c.Jobs[1]
	if img.Format != "qcow2" || img.ImageMode != "skip-zero" || img.KeepImages != 3 {
		t.Errorf("image defaults wrong: %+v", img)
	}
	if c.Jobs[2].Schedule != "" {
		t.Error("manual job should have no schedule")
	}
}

func TestExampleConfigIsValid(t *testing.T) {
	if _, err := Load("../../packaging/vaultforge.example.yaml"); err != nil {
		t.Fatalf("packaging/vaultforge.example.yaml: %v", err)
	}
}

func TestParseRejectsUnknownTarget(t *testing.T) {
	_, err := Parse([]byte("local: {path: /x}\njobs:\n  - {id: a, kind: files, targets: [nope]}\n"))
	if err == nil {
		t.Fatal("expected error for unknown target")
	}
}

func TestParseRequiresLocal(t *testing.T) {
	if _, err := Parse([]byte("jobs: []\n")); err == nil {
		t.Fatal("expected error when local.path is missing")
	}
}

func TestSaveRoundTripAndBackup(t *testing.T) {
	dir := t.TempDir()
	p := dir + "/vf.yaml"
	orig := "server_name: s\nlocal: {path: /x}\ntargets: [{name: r, endpoint: h:9000, bucket: b}]\njobs: [{id: f, kind: files, targets: [r]}]\n"
	os.WriteFile(p, []byte(orig), 0o600)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	c.Jobs = append(c.Jobs, Job{ID: "weekly-image", Kind: KindImage, Device: "/dev/sda", Stream: true, Targets: []string{"r"}, Format: "raw"})
	if err := Save(p, c); err != nil {
		t.Fatal(err)
	}
	c2, err := Load(p)
	if err != nil || len(c2.Jobs) != 2 || !c2.Jobs[1].Stream || !c2.Update.IsEnabled() {
		t.Fatalf("reload: %v %+v", err, c2)
	}
	if b, _ := os.ReadFile(p + ".bak"); string(b) != orig {
		t.Fatal("backup missing")
	}
	c2.Jobs = append(c2.Jobs, Job{ID: "bad", Kind: KindImage, Stream: true}) // no device, no targets
	if err := Save(p, c2); err == nil {
		t.Fatal("saved an invalid config")
	}
}
