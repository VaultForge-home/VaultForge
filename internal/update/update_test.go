package update

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNewer(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"v0.2.0", "v0.1.9", true},
		{"v0.1.0", "31773a4", true}, // dev build updates to first release
		{"v1.0.0", "v1.0.0-beta.2", true},
		{"v1.0.0-beta.2", "v1.0.0-beta.1", true},
		{"v0.1.0", "v0.1.0", false},
		{"v0.1.0", "v0.2.0", false},
	}
	for _, c := range cases {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%s, %s) = %v", c.a, c.b, got)
		}
	}
}

func TestInWindow(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 1, 1, h, m, 0, 0, time.UTC) }
	if !InWindow("04:00-06:00", at(5, 0)) || InWindow("04:00-06:00", at(6, 0)) {
		t.Error("simple window wrong")
	}
	if !InWindow("23:00-02:00", at(1, 30)) || InWindow("23:00-02:00", at(12, 0)) {
		t.Error("midnight window wrong")
	}
}

func TestBuiltInKeyIsValid(t *testing.T) {
	b, err := base64.StdEncoding.DecodeString(PublicKey)
	if err != nil || len(b) != ed25519.PublicKeySize {
		t.Fatal("PublicKey is not a base64 Ed25519 key")
	}
}

// fakeGitHub serves releases and assets signed with a test key.
func fakeGitHub(t *testing.T, tag string, published time.Time, assets map[string][]byte, priv ed25519.PrivateKey) *httptest.Server {
	m := Manifest{Version: tag, Assets: map[string]string{}}
	for name, body := range assets {
		sum := sha256.Sum256(body)
		m.Assets[name] = hex.EncodeToString(sum[:])
	}
	mb, _ := json.Marshal(m)
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, mb))
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/"+Repo+"/releases", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]Release{{Tag: "v9.9.9-beta.1", Prerelease: true}, {Tag: tag, PublishedAt: published}})
	})
	mux.HandleFunc("/"+Repo+"/releases/download/"+tag+"/", func(w http.ResponseWriter, r *http.Request) {
		name := filepath.Base(r.URL.Path)
		switch name {
		case "manifest.json":
			w.Write(mb)
		case "manifest.json.sig":
			io.WriteString(w, sig)
		default:
			if b, ok := assets[name]; ok {
				w.Write(b)
				return
			}
			http.NotFound(w, r)
		}
	})
	return httptest.NewServer(mux)
}

func TestClientEndToEnd(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	srv := fakeGitHub(t, "v0.3.0", time.Now(), map[string][]byte{"agent-bin": []byte("NEW")}, priv)
	defer srv.Close()
	c := &Client{APIBase: srv.URL, DLBase: srv.URL, PublicKey: base64.StdEncoding.EncodeToString(pub)}

	rel, err := c.Latest(context.Background(), false)
	if err != nil || rel.Tag != "v0.3.0" {
		t.Fatalf("latest = %v, %v (beta must be skipped)", rel, err)
	}
	m, err := c.Manifest(context.Background(), rel.Tag)
	if err != nil {
		t.Fatal(err)
	}
	p, err := c.Download(context.Background(), m, "agent-bin", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "NEW" {
		t.Fatal("wrong content")
	}

	// A manifest signed by another key is rejected.
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	evil := fakeGitHub(t, "v0.3.0", time.Now(), map[string][]byte{"agent-bin": []byte("EVIL")}, otherPriv)
	defer evil.Close()
	c2 := &Client{APIBase: evil.URL, DLBase: evil.URL, PublicKey: c.PublicKey}
	if _, err := c2.Manifest(context.Background(), "v0.3.0"); err == nil {
		t.Fatal("accepted a manifest signed with the wrong key")
	}
}

func TestStableWaitsForCanary(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	srv := fakeGitHub(t, "v0.3.0", time.Now().Add(-2*time.Hour), map[string][]byte{AgentAsset(): []byte("x")}, priv)
	defer srv.Close()
	u := &AgentUpdater{
		Settings: Settings{Enabled: true, Channel: "stable"},
		Version:  "v0.2.0",
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Client:   &Client{APIBase: srv.URL, DLBase: srv.URL, PublicKey: base64.StdEncoding.EncodeToString(pub)},
		Restart:  func() { t.Fatal("stable server updated before the delay") },
	}
	if err := u.Check(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if st := u.Status(); st.Latest != "v0.3.0" || st.Pending == "" {
		t.Fatalf("status %+v", st)
	}
}

func TestSwapAndRollback(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "agent")
	os.WriteFile(exe, []byte("v1"), 0o755)
	nf := filepath.Join(dir, "agent.download")
	os.WriteFile(nf, []byte("v2"), 0o755)
	if err := Swap(exe, nf); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "v2" {
		t.Fatal("swap failed")
	}
	if err := Rollback(exe); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "v1" {
		t.Fatal(fmt.Sprintf("rollback failed: %s", b))
	}
}
