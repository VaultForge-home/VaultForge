package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/VaultForge-home/vaultforge/desktop/internal/vault"
)

// Snapshots lists restore points of a server from "local" or a target.
func (a *App) Snapshots(server, source string) (json.RawMessage, error) {
	var raw json.RawMessage
	err := a.agentCall(server, http.MethodGet, "/v1/snapshots?source="+url.QueryEscape(source), &raw)
	return raw, err
}

// Browse lists one folder of a snapshot.
func (a *App) Browse(server, source, snapshot, path string) (json.RawMessage, error) {
	q := url.Values{"source": {source}, "snapshot": {snapshot}, "path": {path}}
	var raw json.RawMessage
	err := a.agentCall(server, http.MethodGet, "/v1/browse?"+q.Encode(), &raw)
	return raw, err
}

func (a *App) post(server, path string, body any) error {
	ag, c, err := a.agent(server)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(body)
	return c.callBody(a.ctx, http.MethodPost, strings.TrimRight(ag.URL, "/")+path, bytes.NewReader(b), nil)
}

// StartRestore starts a restore on the agent (see jobs.RestoreRequest).
func (a *App) StartRestore(server string, req map[string]any) error {
	return a.post(server, "/v1/restore", req)
}

// Images lists a server's disk images.
func (a *App) Images(server string) (json.RawMessage, error) {
	var raw json.RawMessage
	err := a.agentCall(server, http.MethodGet, "/v1/images", &raw)
	return raw, err
}

// ProxmoxSettings are stored in settings.json; the token secret in the vault.
type ProxmoxSettings struct {
	BaseURL       string `json:"base_url"`
	TokenID       string `json:"token_id"`
	Node          string `json:"node"`
	ImportStorage string `json:"import_storage"`
	DiskStorage   string `json:"disk_storage"`
	Bridge        string `json:"bridge"`
	InsecureTLS   bool   `json:"insecure_tls"`
	HasSecret     bool   `json:"has_secret"`
}

// GetProxmox returns the saved Proxmox settings (no secret).
func (a *App) GetProxmox() (ProxmoxSettings, error) {
	s, err := loadSettings()
	if err != nil {
		return ProxmoxSettings{}, err
	}
	p := s.Proxmox
	v, _ := vault.Default()
	p.HasSecret = v != nil && v.Has("proxmox_secret")
	return p, nil
}

// SaveProxmox stores Proxmox settings; an empty secret keeps the old one.
func (a *App) SaveProxmox(p ProxmoxSettings, secret string) error {
	if !strings.HasPrefix(p.BaseURL, "https://") {
		return errors.New("Proxmox address must start with https:// (port 8006)")
	}
	if secret != "" {
		v, err := vault.Default()
		if err != nil {
			return err
		}
		if err := v.Set("proxmox_secret", secret); err != nil {
			return err
		}
	}
	p.HasSecret = false
	return updateSettings(func(s *Settings) error { s.Proxmox = p; return nil })
}

// StartExport asks the agent to turn its newest disk image into a VM.
// For Proxmox the API token is added here, from the vault.
func (a *App) StartExport(server string, req map[string]any) error {
	if req["to"] == "proxmox" {
		p, err := a.GetProxmox()
		if err != nil {
			return err
		}
		v, _ := vault.Default()
		secret, _ := v.Get("proxmox_secret")
		if p.BaseURL == "" || secret == "" {
			return errors.New("add your Proxmox details in Settings first")
		}
		req["proxmox"] = map[string]any{
			"base_url": p.BaseURL, "token_id": p.TokenID, "token_secret": secret, "node": p.Node,
			"import_storage": p.ImportStorage, "disk_storage": p.DiskStorage, "bridge": p.Bridge, "insecure_tls": p.InsecureTLS,
		}
	}
	return a.post(server, "/v1/export", req)
}

// DownloadFile saves a restored .zip or exported .ova to this PC.
func (a *App) DownloadFile(server, name string) (string, error) {
	path, err := wruntime.SaveFileDialog(a.ctx, wruntime.SaveDialogOptions{DefaultFilename: name, Title: "Save " + name})
	if err != nil || path == "" {
		return "", err
	}
	ag, c, err := a.agent(server)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(a.ctx, http.MethodGet, strings.TrimRight(ag.URL, "/")+"/v1/downloads/"+url.PathEscape(name), nil)
	if err != nil {
		return "", err
	}
	// Large files: no overall timeout, the transport still has its TLS one.
	hc := *c.http
	hc.Timeout = 0
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download: %s", resp.Status)
	}
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return "", err
	}
	return path, f.Close()
}
