package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/VaultForge-home/vaultforge/desktop/internal/provision"
	"github.com/VaultForge-home/vaultforge/desktop/internal/vault"
	"github.com/VaultForge-home/vaultforge/internal/recovery"
	"github.com/VaultForge-home/vaultforge/internal/update"
)

// ISOAsset is the base recovery ISO in every release.
const ISOAsset = "vaultforge-recovery-amd64.iso"

// SaveServerKey stores the encryption key of a server set up by hand, so the
// key bundle and the recovery ISO can restore it.
func (a *App) SaveServerKey(server, key string) error {
	key = strings.TrimSpace(key)
	if server == "" || len(key) < 16 {
		return errors.New("enter the server name and its full encryption key")
	}
	v, err := vault.Default()
	if err != nil {
		return err
	}
	if err := v.Set("restic:"+server, key); err != nil {
		return err
	}
	return a.uploadBundle()
}

// ISOEvent reports progress of CreateRecoveryISO ("iso" events).
type ISOEvent struct {
	Label   string  `json:"label"`
	Percent float64 `json:"percent"`
	Done    bool    `json:"done"`
	Path    string  `json:"path,omitempty"`
	Error   string  `json:"error,omitempty"`
}

func (a *App) emitISO(e ISOEvent) {
	if a.ctx != nil {
		wruntime.EventsEmit(a.ctx, "iso", e)
	}
}

// ISOInfo tells the Settings page what an ISO made now would contain.
type ISOInfo struct {
	Servers     []string `json:"servers"`
	MissingKeys []string `json:"missing_keys"` // servers the app has no key for
	Targets     []string `json:"targets"`
	NetBird     bool     `json:"netbird"`
	Release     string   `json:"release"`
}

// RecoveryISOInfo describes what Create recovery ISO would include.
func (a *App) RecoveryISOInfo() (ISOInfo, error) {
	s, err := loadSettings()
	if err != nil {
		return ISOInfo{}, err
	}
	v, err := vault.Default()
	if err != nil {
		return ISOInfo{}, err
	}
	info := ISOInfo{NetBird: s.NetBirdURL != "" && v.Has("netbird_token")}
	for _, k := range v.Keys("restic:") {
		info.Servers = append(info.Servers, strings.TrimPrefix(k, "restic:"))
	}
	for _, ag := range s.Agents {
		if !v.Has("restic:" + ag.Name) {
			info.MissingKeys = append(info.MissingKeys, ag.Name)
		}
	}
	for _, t := range s.Targets {
		info.Targets = append(info.Targets, t.Name)
	}
	if rel, err := (&update.Client{}).Latest(a.ctx, false); err == nil {
		info.Release = rel.Tag
	}
	return info, nil
}

// CreateRecoveryISO downloads the signed base ISO, seals this app's
// recovery config with the master passphrase into its slot, and saves it in
// Downloads. Progress arrives as "iso" events; it returns at once.
func (a *App) CreateRecoveryISO(passphrase string) error {
	v, err := vault.Default()
	if err != nil {
		return err
	}
	stored, _ := v.Get("master_passphrase")
	if stored == "" {
		return errors.New("set a master passphrase in Settings first")
	}
	if passphrase != stored {
		return errors.New("that is not the master passphrase saved in this app")
	}
	go func() {
		path, err := a.buildISO(passphrase)
		if err != nil {
			a.emitISO(ISOEvent{Error: err.Error()})
			return
		}
		a.emitISO(ISOEvent{Done: true, Path: path, Label: "Saved", Percent: 100})
	}()
	return nil
}

func (a *App) buildISO(passphrase string) (string, error) {
	ctx, cancel := context.WithTimeout(a.ctx, time.Hour)
	defer cancel()
	v, err := vault.Default()
	if err != nil {
		return "", err
	}
	s, err := loadSettings()
	if err != nil {
		return "", err
	}
	targets, err := a.s3Targets(v, s)
	if err != nil {
		return "", err
	}
	if len(targets) == 0 {
		return "", errors.New("add a storage target in Settings first")
	}
	servers := map[string]string{}
	for _, k := range v.Keys("restic:") {
		key, _ := v.Get(k)
		servers[strings.TrimPrefix(k, "restic:")] = key
	}
	if len(servers) == 0 {
		return "", errors.New("the app has no server encryption keys yet")
	}

	a.emitISO(ISOEvent{Label: "Creating the NetBird recovery key"})
	token, _ := v.Get("netbird_token")
	nb := &provision.NetBird{BaseURL: s.NetBirdURL, Token: token}
	setupKey, err := nb.RecoveryKey(ctx, "recovery", 365)
	if err != nil {
		return "", err
	}
	ca, err := loadCA(v, s)
	if err != nil {
		return "", err
	}
	certPEM, keyPEM, err := ca.IssueAgent("recovery")
	if err != nil {
		return "", err
	}
	sealed, err := recovery.Seal(recovery.Config{
		NetBirdURL: s.NetBirdURL, SetupKey: setupKey, Targets: targets, Servers: servers,
		CACert: string(ca.CertPEM), Cert: string(certPEM), Key: string(keyPEM),
	}, passphrase)
	if err != nil {
		return "", err
	}

	a.emitISO(ISOEvent{Label: "Finding the newest release"})
	uc := &update.Client{}
	rel, err := uc.Latest(ctx, false)
	if err != nil {
		return "", err
	}
	man, err := uc.Manifest(ctx, rel.Tag)
	if err != nil {
		return "", err
	}
	if _, ok := man.Assets[ISOAsset]; !ok {
		return "", fmt.Errorf("release %s has no recovery ISO yet", rel.Tag)
	}
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, "Downloads")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	a.emitISO(ISOEvent{Label: "Downloading the base ISO " + rel.Tag})
	done := make(chan struct{})
	go a.watchDownload(filepath.Join(dir, ISOAsset+".download"), done)
	tmp, err := uc.Download(ctx, man, ISOAsset, dir)
	close(done)
	if err != nil {
		return "", err
	}
	a.emitISO(ISOEvent{Label: "Writing your encrypted recovery config", Percent: 99})
	if err := recovery.Patch(tmp, sealed); err != nil {
		os.Remove(tmp)
		return "", err
	}
	out := filepath.Join(dir, "VaultForge-Recovery-"+time.Now().Format("2006-01-02")+".iso")
	os.Remove(out)
	if err := os.Rename(tmp, out); err != nil {
		return "", err
	}
	return out, nil
}

// watchDownload reports download progress by the file's size (~600 MB).
func (a *App) watchDownload(path string, done chan struct{}) {
	const approx = 600 << 20
	for {
		select {
		case <-done:
			return
		case <-time.After(time.Second):
		}
		if st, err := os.Stat(path); err == nil {
			pct := float64(st.Size()) / approx * 100
			if pct > 98 {
				pct = 98
			}
			a.emitISO(ISOEvent{Label: "Downloading the base ISO", Percent: pct})
		}
	}
}

// ---- recovery consoles ----

// ConsoleInfo is a booted recovery ISO, found through NetBird.
type ConsoleInfo struct {
	Name   string          `json:"name"`
	IP     string          `json:"ip"`
	Online bool            `json:"online"`
	Error  string          `json:"error,omitempty"`
	Status json.RawMessage `json:"status,omitempty"`
}

func (a *App) consoleClient() (*agentClient, error) {
	s, err := loadSettings()
	if err != nil {
		return nil, err
	}
	return clientFor(s, recovery.ConsoleName)
}

// RecoveryConsoles lists booted, unlocked recovery ISOs.
func (a *App) RecoveryConsoles() ([]ConsoleInfo, error) {
	s, err := loadSettings()
	if err != nil {
		return nil, err
	}
	v, err := vault.Default()
	if err != nil {
		return nil, err
	}
	token, _ := v.Get("netbird_token")
	if s.NetBirdURL == "" || token == "" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
	defer cancel()
	peers, err := (&provision.NetBird{BaseURL: s.NetBirdURL, Token: token}).Peers(ctx)
	if err != nil {
		return nil, err
	}
	c, err := a.consoleClient()
	if err != nil {
		return nil, err
	}
	var out []ConsoleInfo
	for _, p := range peers {
		if !strings.HasPrefix(p.Name, "recovery-") || !p.Connected {
			continue
		}
		ci := ConsoleInfo{Name: p.Name, IP: p.IP}
		var raw json.RawMessage
		if err := c.call(ctx, http.MethodGet, "https://"+p.IP+":7420/v1/status", &raw); err != nil {
			ci.Error = "booted but not unlocked yet (" + err.Error() + ")"
		} else {
			ci.Online, ci.Status = true, raw
		}
		out = append(out, ci)
	}
	return out, nil
}

// ConsoleImages lists a server's disk images as the console sees them.
func (a *App) ConsoleImages(ip, server, source string) (json.RawMessage, error) {
	c, err := a.consoleClient()
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	err = c.call(a.ctx, http.MethodGet, "https://"+ip+":7420/v1/recovery/images?"+url.Values{"server": {server}, "source": {source}}.Encode(), &raw)
	return raw, err
}

// ConsoleRestore starts a restore on a console (see recovery.Request).
func (a *App) ConsoleRestore(ip string, req map[string]any) error {
	c, err := a.consoleClient()
	if err != nil {
		return err
	}
	b, _ := json.Marshal(req)
	return c.callBody(a.ctx, http.MethodPost, "https://"+ip+":7420/v1/recovery/restore", bytes.NewReader(b), nil)
}

// ConsolePowerOff shuts a console down (after detaching nothing yet).
func (a *App) ConsolePowerOff(ip string) error {
	c, err := a.consoleClient()
	if err != nil {
		return err
	}
	return c.call(a.ctx, http.MethodPost, "https://"+ip+":7420/v1/recovery/poweroff", nil)
}
