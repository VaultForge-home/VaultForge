package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/VaultForge-home/vaultforge/desktop/internal/provision"
	"github.com/VaultForge-home/vaultforge/desktop/internal/vault"
)

// RebuildInfo tells the Disaster recovery page what the app knows about a
// lost server.
type RebuildInfo struct {
	Name     string   `json:"name"`
	Online   bool     `json:"online"`
	HasKey   bool     `json:"has_key"`   // encryption key is in the vault
	Targets  []string `json:"targets"`   // where its backups can come from
	LastSeen string   `json:"last_seen"` // from NetBird, when known
}

// RebuildCandidates lists every server with what a rebuild would use.
func (a *App) RebuildCandidates() ([]RebuildInfo, error) {
	s, err := loadSettings()
	if err != nil {
		return nil, err
	}
	v, err := vault.Default()
	if err != nil {
		return nil, err
	}
	st, _ := a.Servers()
	online := map[string]bool{}
	for _, x := range st {
		online[x.Name] = x.Online
	}
	var targets []string
	for _, t := range s.Targets {
		targets = append(targets, t.Name)
	}
	var out []RebuildInfo
	for _, ag := range s.Agents {
		out = append(out, RebuildInfo{Name: ag.Name, Online: online[ag.Name], HasKey: v.Has("restic:" + ag.Name), Targets: targets})
	}
	return out, nil
}

// RebuildRequest comes from the Disaster recovery page.
type RebuildRequest struct {
	InstallRequest
	Source    string `json:"source"`     // target holding the backups
	ResticKey string `json:"restic_key"` // only if the app doesn't have it
}

func (a *App) emitRebuild(e InstallEvent) {
	if a.ctx != nil {
		wruntime.EventsEmit(a.ctx, "rebuild", e)
	}
}

// Rebuild puts a lost server back on a new machine from S3. Progress comes
// as "rebuild" events.
func (a *App) Rebuild(req RebuildRequest) error {
	v, err := vault.Default()
	if err != nil {
		return err
	}
	if req.ResticKey = strings.TrimSpace(req.ResticKey); req.ResticKey != "" {
		if err := v.Set("restic:"+req.Name, req.ResticKey); err != nil {
			return err
		}
	}
	if !v.Has("restic:" + req.Name) {
		return errors.New("enter the server's encryption key (from your password manager)")
	}
	if req.User == "" {
		req.User = "root"
	}
	s, _ := loadSettings()
	token, _ := v.Get("netbird_token")
	nb := &provision.NetBird{BaseURL: s.NetBirdURL, Token: token}
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	// The new machine takes over the name, so the old peer has to go.
	if peer, err := nb.FindPeer(ctx, req.Name); err == nil && peer != nil {
		if peer.Connected {
			return fmt.Errorf("%s is still connected to NetBird; rebuild only replaces a server that is gone", req.Name)
		}
		if err := nb.DeletePeer(ctx, peer.ID); err != nil {
			return fmt.Errorf("remove the old NetBird peer: %w", err)
		}
	}
	plan, _, err := a.prepare(req.Name, string(provision.PlanRecommended), "rebuild")
	if err != nil {
		return err
	}
	script, err := provision.Script(*plan)
	if err != nil {
		return err
	}
	go a.runRebuild(req, script)
	return nil
}

func (a *App) runRebuild(req RebuildRequest, script string) {
	ctx, cancel := context.WithTimeout(a.ctx, 8*time.Hour)
	defer cancel()
	fail := func(err error) { a.emitRebuild(InstallEvent{Server: req.Name, Error: err.Error()}) }
	step := func(n int, label string) { a.emitRebuild(InstallEvent{Server: req.Name, Step: n, Label: label}) }

	var nbIP string
	step(1, "Installing NetBird, the agent and the old server's keys")
	err := provision.RunScript(ctx, provision.SSHTarget{Host: req.Host, User: req.User, Password: req.Password, KeyPEM: req.KeyPEM, Fingerprint: req.Fingerprint}, script, func(line string) {
		if strings.HasPrefix(line, "VF-IP ") {
			nbIP = strings.TrimSpace(strings.TrimPrefix(line, "VF-IP "))
		}
	})
	if err != nil {
		fail(err)
		return
	}
	step(2, "Connecting to the new agent")
	if err := a.waitForAgent(ctx, req.Name, nbIP, 3*time.Minute); err != nil {
		fail(err)
		return
	}
	if err := updateSettings(func(s *Settings) error {
		for i := range s.Agents {
			if s.Agents[i].Name == req.Name {
				s.Agents[i].URL, s.Agents[i].ServerName, s.Agents[i].Host = "https://"+nbIP+":7420", req.Name+provision.AgentDomain, req.Host
			}
		}
		return nil
	}); err != nil {
		fail(err)
		return
	}

	step(3, "Restoring files, databases and Docker volumes from "+req.Source)
	if err := a.post(req.Name, "/v1/restore", map[string]any{
		"source": req.Source, "snapshot": "latest", "kind": "server", "confirm": req.Name, "safety": false, "stop_docker": true,
	}); err != nil {
		fail(err)
		return
	}
	if err := a.waitTask(ctx, req.Name, "restore"); err != nil {
		fail(err)
		return
	}

	step(4, "Rebooting into the restored system")
	b, _ := json.Marshal(map[string]string{"confirm": req.Name})
	if ag, c, err := a.agent(req.Name); err == nil {
		_ = c.callBody(ctx, http.MethodPost, ag.URL+"/v1/reboot", bytes.NewReader(b), nil)
	}
	time.Sleep(20 * time.Second)
	if err := a.waitForAgent(ctx, req.Name, nbIP, 10*time.Minute); err != nil {
		fail(fmt.Errorf("the server did not come back after the reboot: %w", err))
		return
	}

	step(5, "Resuming backups (first run downloads the backup history)")
	if err := a.RunJob(req.Name, "nightly-files"); err != nil {
		fail(err)
		return
	}
	if err := a.waitJob(ctx, req.Name, "nightly-files"); err != nil {
		fail(err)
		return
	}
	_ = a.uploadBundle()
	a.emitRebuild(InstallEvent{Server: req.Name, Step: 6, Label: req.Name + " is back", Done: true})
}

// waitTask polls until a restore or export finishes.
func (a *App) waitTask(ctx context.Context, server, task string) error {
	seen := false
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
		var st struct {
			Tasks map[string]struct {
				Running bool `json:"running"`
				Last    *struct {
					Status  string `json:"status"`
					Message string `json:"message"`
				} `json:"last"`
			} `json:"tasks"`
		}
		if err := a.agentCall(server, http.MethodGet, "/v1/status", &st); err != nil {
			continue
		}
		t := st.Tasks[task]
		if t.Running {
			seen = true
			continue
		}
		if t.Last != nil && (seen || t.Last.Status != "") {
			if t.Last.Status == "failed" {
				return errors.New(t.Last.Message)
			}
			return nil
		}
	}
}
