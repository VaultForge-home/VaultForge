package recovery

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/VaultForge-home/vaultforge/internal/config"
)

// fakeISO places an empty slot somewhere in the middle of random data,
// straddling read-buffer boundaries.
func fakeISO(t *testing.T) (string, int64) {
	t.Helper()
	pre := make([]byte, 4<<20-10) // marker crosses the 4 MiB read boundary
	rand.Read(pre)
	post := make([]byte, 3<<20)
	rand.Read(post)
	p := filepath.Join(t.TempDir(), "base.iso")
	os.WriteFile(p, append(append(pre, EmptySlot()...), post...), 0o600)
	return p, int64(len(pre))
}

func TestPatchAndRead(t *testing.T) {
	iso, off := fakeISO(t)
	before, _ := os.ReadFile(iso)
	cfg := Config{NetBirdURL: "https://vpn.example.net", SetupKey: "K", Servers: map[string]string{"game-vps": "restic-key"},
		Targets: []config.S3Target{{Name: "rustfs", Endpoint: "100.71.103.57:9000", Bucket: "vaultforge"}}}
	sealed, err := Seal(cfg, "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if err := Patch(iso, sealed); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(iso)
	if len(after) != len(before) || !bytes.Equal(after[:off], before[:off]) || !bytes.Equal(after[off+SlotSize:], before[off+SlotSize:]) {
		t.Fatal("patch changed bytes outside the slot")
	}
	payload, err := parseSlot(after[off : off+SlotSize])
	if err != nil {
		t.Fatal(err)
	}
	got, err := Unseal(payload, "correct horse battery")
	if err != nil || got.Servers["game-vps"] != "restic-key" || got.Targets[0].Name != "rustfs" {
		t.Fatalf("unseal: %v %+v", err, got)
	}
	if _, err := Unseal(payload, "wrong passphrase!!"); err == nil {
		t.Fatal("wrong passphrase accepted")
	}
	// Patching again (a newer config) works: the marker is still there once.
	if err := Patch(iso, []byte("x")); err != nil {
		t.Fatal(err)
	}
}

func TestEmptySlotReadsAsNil(t *testing.T) {
	p, err := parseSlot(EmptySlot())
	if err != nil || p != nil {
		t.Fatalf("%v %v", p, err)
	}
}

func TestPatchRefusesNonVaultForgeISO(t *testing.T) {
	p := filepath.Join(t.TempDir(), "other.iso")
	os.WriteFile(p, make([]byte, 1<<20), 0o600)
	if err := Patch(p, []byte("x")); err == nil {
		t.Fatal("patched an ISO without a slot")
	}
}

func TestBinaryDoesNotContainMarker(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Skip()
	}
	b, _ := os.ReadFile(exe)
	if bytes.Contains(b, []byte(Marker)) {
		t.Fatal("the compiled binary contains the slot marker; the ISO would have two")
	}
}
