package vault

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestVault(t *testing.T) {
	p := filepath.Join(t.TempDir(), "vault.json")
	v := Open(p)
	if err := v.Set("restic:game-vps", "s3cret value"); err != nil {
		t.Fatal(err)
	}
	v.Set("restic:mail-vps", "x")
	v.Set("netbird_token", "nbp_123")
	raw, _ := os.ReadFile(p)
	if runtime.GOOS == "windows" && strings.Contains(string(raw), "czNjcmV0") {
		t.Fatal("value stored without DPAPI")
	}
	if got, _ := v.Get("restic:game-vps"); got != "s3cret value" {
		t.Fatalf("got %q", got)
	}
	if keys := v.Keys("restic:"); strings.Join(keys, ",") != "restic:game-vps,restic:mail-vps" {
		t.Fatalf("keys %v", keys)
	}
	v.Delete("netbird_token")
	if v.Has("netbird_token") {
		t.Fatal("delete failed")
	}
	if st, _ := os.Stat(p); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("vault file mode %v", st.Mode().Perm())
	}
}
