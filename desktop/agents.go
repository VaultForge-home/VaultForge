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
)

// AgentEntry is one server the desktop app manages.
type AgentEntry struct {
	Name string `json:"name"`
	URL  string `json:"url"` // https://100.64.0.5:7420 (NetBird address)
}

// Settings are stored in %APPDATA%\VaultForge\settings.json.
type Settings struct {
	Agents []AgentEntry `json:"agents"`
	// Client certificate the app presents to agents (mutual TLS).
	ClientCert string `json:"client_cert"`
	ClientKey  string `json:"client_key"`
	// CA that signed the agents' server certificates.
	AgentCA string `json:"agent_ca"`
}

func settingsPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "VaultForge", "settings.json"), nil
}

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

// agentClient talks to one agent's API.
type agentClient struct {
	http *http.Client
}

var (
	clientOnce sync.Once
	sharedHTTP *http.Client
	clientErr  error
)

func newAgentClient(s *Settings) (*agentClient, error) {
	clientOnce.Do(func() {
		tlsCfg := &tls.Config{MinVersion: tls.VersionTLS13}
		if s.ClientCert != "" {
			cert, err := tls.LoadX509KeyPair(s.ClientCert, s.ClientKey)
			if err != nil {
				clientErr = fmt.Errorf("load client certificate: %w", err)
				return
			}
			tlsCfg.Certificates = []tls.Certificate{cert}
		}
		if s.AgentCA != "" {
			pem, err := os.ReadFile(s.AgentCA)
			if err != nil {
				clientErr = err
				return
			}
			pool := x509.NewCertPool()
			pool.AppendCertsFromPEM(pem)
			tlsCfg.RootCAs = pool
		}
		sharedHTTP = &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{TLSClientConfig: tlsCfg}}
	})
	if clientErr != nil {
		return nil, clientErr
	}
	return &agentClient{http: sharedHTTP}, nil
}

func (c *agentClient) call(ctx context.Context, method, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s: %s", resp.Status, body)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(body, out)
}
