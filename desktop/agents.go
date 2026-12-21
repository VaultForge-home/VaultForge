package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/VaultForge-home/vaultforge/desktop/internal/provision"
	"github.com/VaultForge-home/vaultforge/desktop/internal/vault"
	"github.com/VaultForge-home/vaultforge/internal/config"
)

// AgentEntry is one server the desktop app manages.
type AgentEntry struct {
	Name string `json:"name"`
	URL  string `json:"url"` // https://100.64.0.5:7420 (NetBird address)
	// ServerName is the name in the agent's certificate, for agents the app
	// installed ("<name>.agents.vaultforge"). Empty = verify the URL's IP.
	ServerName string `json:"server_name,omitempty"`
	Host       string `json:"host,omitempty"` // public address used for install/rebuild
}

// Target is an S3 storage target. Its secret key lives in the vault.
type Target struct {
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
	Region   string `json:"region"`
	Bucket   string `json:"bucket"`
	UseSSL   bool   `json:"use_ssl"`
	NoDelete bool   `json:"no_delete"`
	// AccessKey is not secret on its own; the secret key is in the vault.
	AccessKey string `json:"access_key"`
}

// Settings are stored in %APPDATA%\VaultForge\settings.json. No secrets here.
type Settings struct {
	Agents []AgentEntry `json:"agents"`
	// Certificates from a manual setup (kept working after the upgrade).
	ClientCert string `json:"client_cert,omitempty"`
	ClientKey  string `json:"client_key,omitempty"`
	AgentCA    string `json:"agent_ca,omitempty"`

	NetBirdURL   string          `json:"netbird_url,omitempty"`
	NetBirdGroup string          `json:"netbird_group,omitempty"`
	Targets      []Target        `json:"targets,omitempty"`
	Proxmox      ProxmoxSettings `json:"proxmox,omitempty"`
}

func appDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "VaultForge"), nil
}

func settingsPath() (string, error) {
	d, err := appDir()
	return filepath.Join(d, "settings.json"), err
}

var settingsMu sync.Mutex

func loadSettings() (*Settings, error) {
	p, err := settingsPath()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return &Settings{}, nil
	}
	if err != nil {
		return nil, err
	}
	var s Settings
	return &s, json.Unmarshal(b, &s)
}

func saveSettings(s *Settings) error {
	p, err := settingsPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	return os.WriteFile(p, b, 0o600)
}

// updateSettings loads, changes and saves settings under a lock.
func updateSettings(f func(*Settings) error) error {
	settingsMu.Lock()
	defer settingsMu.Unlock()
	s, err := loadSettings()
	if err != nil {
		return err
	}
	if err := f(s); err != nil {
		return err
	}
	resetClients()
	return saveSettings(s)
}

// S3Target turns a stored target plus its vaulted secret into agent config.
func (t Target) S3Target(v *vault.Vault) (config.S3Target, error) {
	secret, err := v.Get("s3:" + t.Name)
	if err != nil {
		return config.S3Target{}, err
	}
	return config.S3Target{
		Name: t.Name, Endpoint: t.Endpoint, Region: t.Region, Bucket: t.Bucket,
		UseSSL: t.UseSSL, NoDelete: t.NoDelete, AccessKey: t.AccessKey, SecretKey: secret,
	}, nil
}

// ---- the app's certificate authority ----

// loadCA returns the app's CA, creating it on first use. If the user did a
// manual setup and ca.key sits next to the CA file in settings, that CA is
// adopted, so agents installed by hand keep working with the same keys.
func loadCA(v *vault.Vault, s *Settings) (*provision.CA, error) {
	dir, err := appDir()
	if err != nil {
		return nil, err
	}
	certPath := filepath.Join(dir, "ca.crt")
	if certPEM, err := os.ReadFile(certPath); err == nil {
		keyPEM, err := v.Get("ca_key")
		if err != nil || keyPEM == "" {
			return nil, fmt.Errorf("CA key missing from the vault")
		}
		return provision.LoadCA(certPEM, []byte(keyPEM))
	}
	var ca *provision.CA
	var keyPEM []byte
	if s.AgentCA != "" {
		certPEM, err1 := os.ReadFile(s.AgentCA)
		kp, err2 := os.ReadFile(filepath.Join(filepath.Dir(s.AgentCA), "ca.key"))
		if err1 == nil && err2 == nil {
			if c, err := provision.LoadCA(certPEM, kp); err == nil {
				ca, keyPEM = c, kp
			}
		}
	}
	if ca == nil {
		if ca, keyPEM, err = provision.NewCA(); err != nil {
			return nil, err
		}
	}
	if err := v.Set("ca_key", string(keyPEM)); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return ca, os.WriteFile(certPath, ca.CertPEM, 0o600)
}

// clientCert returns the app's own client certificate, issuing it once.
func clientCert(v *vault.Vault, ca *provision.CA) (tls.Certificate, error) {
	certPEM, _ := v.Get("client_cert")
	keyPEM, _ := v.Get("client_key")
	if certPEM == "" || keyPEM == "" {
		host, _ := os.Hostname()
		c, k, err := ca.IssueClient("vaultforge-desktop-" + host)
		if err != nil {
			return tls.Certificate{}, err
		}
		certPEM, keyPEM = string(c), string(k)
		if err := v.Set("client_cert", certPEM); err != nil {
			return tls.Certificate{}, err
		}
		if err := v.Set("client_key", keyPEM); err != nil {
			return tls.Certificate{}, err
		}
	}
	return tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
}

// ---- talking to agents ----

type agentClient struct{ http *http.Client }

var (
	clientsMu sync.Mutex
	clients   = map[string]*agentClient{} // by server name ("" = verify IP)
)

func resetClients() {
	clientsMu.Lock()
	clients = map[string]*agentClient{}
	clientsMu.Unlock()
}

// baseTLS trusts the app CA (and a manual-setup CA) and presents the app's
// client certificate (and a manual-setup one; Go picks whichever the agent asks for).
func baseTLS(s *Settings) (*tls.Config, error) {
	v, err := vault.Default()
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: pool}
	ca, err := loadCA(v, s)
	if err != nil {
		return nil, err
	}
	pool.AppendCertsFromPEM(ca.CertPEM)
	cc, err := clientCert(v, ca)
	if err != nil {
		return nil, err
	}
	cfg.Certificates = append(cfg.Certificates, cc)
	if s.AgentCA != "" {
		if pem, err := os.ReadFile(s.AgentCA); err == nil {
			pool.AppendCertsFromPEM(pem)
		}
	}
	if s.ClientCert != "" {
		if c, err := tls.LoadX509KeyPair(s.ClientCert, s.ClientKey); err == nil {
			cfg.Certificates = append(cfg.Certificates, c)
		}
	}
	return cfg, nil
}

func clientFor(s *Settings, serverName string) (*agentClient, error) {
	clientsMu.Lock()
	defer clientsMu.Unlock()
	if c, ok := clients[serverName]; ok {
		return c, nil
	}
	cfg, err := baseTLS(s)
	if err != nil {
		return nil, err
	}
	cfg.ServerName = serverName
	c := &agentClient{http: &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{TLSClientConfig: cfg}}}
	clients[serverName] = c
	return c, nil
}

func (c *agentClient) call(ctx context.Context, method, url string, out any) error {
	return c.callBody(ctx, method, url, nil, out)
}

func (c *agentClient) callBody(ctx context.Context, method, url string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s: %s", resp.Status, data)
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}
