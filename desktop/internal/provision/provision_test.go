package provision

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/VaultForge-home/vaultforge/internal/config"
)

func TestCAIssueAndVerifyByName(t *testing.T) {
	ca, keyPEM, err := NewCA()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCA(ca.CertPEM, keyPEM); err != nil {
		t.Fatal("reload:", err)
	}
	srvCert, srvKey, _ := ca.IssueAgent("mail-vps")
	cliCert, cliKey, _ := ca.IssueClient("desktop")

	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca.CertPEM)
	sc, _ := tls.X509KeyPair(srvCert, srvKey)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{sc}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert}
	srv.StartTLS()
	defer srv.Close()

	cc, _ := tls.X509KeyPair(cliCert, cliKey)
	// Connect by IP, verify the certificate's name: works before the IP is known.
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		RootCAs: pool, Certificates: []tls.Certificate{cc}, ServerName: "mail-vps" + AgentDomain,
	}}}
	resp, err := c.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	// Without a client certificate the agent refuses.
	c2 := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "mail-vps" + AgentDomain}}}
	if _, err := c2.Get(srv.URL); err == nil {
		t.Fatal("connected without a client certificate")
	}
}

func TestScriptIsValidBash(t *testing.T) {
	ca, _, _ := NewCA()
	cert, key, _ := ca.IssueAgent("mail-vps", net.ParseIP("100.71.1.2"))
	cfg, err := BuildConfig("mail-vps", PlanRecommended, []config.S3Target{{Name: "rustfs", Endpoint: "100.71.103.57:9000", Bucket: "vaultforge", AccessKey: "a", SecretKey: "s$e'c#ret"}})
	if err != nil {
		t.Fatal(err)
	}
	s, err := Script(Plan{
		Name: "mail-vps", ManagementURL: "https://vpn.example.net", SetupKey: "ABC-123",
		Version: "v0.2.0", AgentSHA256: map[string]string{"amd64": "aa", "arm64": "bb"},
		CACertPEM: ca.CertPEM, AgentCertPEM: cert, AgentKeyPEM: key, ResticKey: "k'ey", Config: cfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"VF-DONE", "releases/download/v0.2.0", "__NBIP__", "already installed", "stream: true", "__ROOTDISK__"} {
		if !strings.Contains(s, want) {
			t.Errorf("script missing %q", want)
		}
	}
	if _, err := exec.LookPath("bash"); err == nil {
		p := filepath.Join(t.TempDir(), "s.sh")
		os.WriteFile(p, []byte(s), 0o600)
		if out, err := exec.Command("bash", "-n", p).CombinedOutput(); err != nil {
			t.Fatalf("bash -n: %v: %s", err, out)
		}
	}
	one := OneLiner(s)
	if strings.Contains(one, "--") || strings.Contains(one, "'") {
		t.Fatal("one-liner must survive terminals that mangle dashes and quotes")
	}
	b64 := strings.Fields(one)[1]
	if dec, _ := base64.StdEncoding.DecodeString(b64); string(dec) != s {
		t.Fatal("one-liner does not decode to the script")
	}
}

func TestScriptRejectsBadName(t *testing.T) {
	if _, err := Script(Plan{Name: "Bad Name;rm"}); err == nil {
		t.Fatal("accepted an unsafe name")
	}
}

func TestBundleRoundTrip(t *testing.T) {
	b := Bundle{CACert: "c", Servers: map[string]ServerSecrets{"game-vps": {ResticKey: "k1", Config: "server_name: game-vps"}}}
	data, err := Seal(b, "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "k1") {
		t.Fatal("bundle not encrypted")
	}
	got, err := Open(data, "correct horse battery")
	if err != nil || got.Servers["game-vps"].ResticKey != "k1" {
		t.Fatalf("open: %v %+v", err, got)
	}
	if _, err := Open(data, "wrong passphrase!!"); err == nil {
		t.Fatal("opened with the wrong passphrase")
	}
}

func TestNetBirdSetupKey(t *testing.T) {
	var created map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Token nbp_test" {
			http.Error(w, "unauthorized", 401)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/groups":
			json.NewEncoder(w).Encode([]map[string]string{{"id": "g1", "name": "servers"}})
		case "POST /api/setup-keys":
			json.NewDecoder(r.Body).Decode(&created)
			json.NewEncoder(w).Encode(map[string]string{"key": "SETUP-KEY-1"})
		case "GET /api/peers":
			json.NewEncoder(w).Encode([]Peer{{ID: "p1", Name: "mail-vps", IP: "100.71.1.2", Connected: true}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	nb := &NetBird{BaseURL: srv.URL, Token: "nbp_test"}
	key, err := nb.SetupKey(context.Background(), "mail-vps", "servers")
	if err != nil || key != "SETUP-KEY-1" {
		t.Fatalf("%v %q", err, key)
	}
	if created["type"] != "one-off" || created["usage_limit"].(float64) != 1 || created["expires_in"].(float64) != 3600 {
		t.Fatalf("setup key request %+v", created)
	}
	if _, err := nb.RecoveryKey(context.Background(), "servers", 365); err != nil {
		t.Fatal(err)
	}
	if created["type"] != "reusable" || created["ephemeral"] != true || created["expires_in"].(float64) != 365*86400 {
		t.Fatalf("recovery key request %+v", created)
	}
	p, err := nb.FindPeer(context.Background(), "MAIL-VPS")
	if err != nil || p == nil || p.IP != "100.71.1.2" {
		t.Fatalf("find peer: %v %+v", err, p)
	}
}
