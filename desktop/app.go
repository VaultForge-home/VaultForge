package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/VaultForge-home/vaultforge/desktop/internal/vault"
	"github.com/VaultForge-home/vaultforge/internal/config"
)

// App is bound into the frontend: every exported method becomes a
// JavaScript function under window.go.main.App.
type App struct {
	ctx context.Context
	upd *selfUpdater
}

// NewApp creates the app.
func NewApp() *App { return &App{upd: newSelfUpdater()} }

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	a.upd.start(ctx)
}

// shutdown installs a downloaded update so the next launch runs it.
func (a *App) shutdown(context.Context) { a.upd.install() }

// ServerStatus is one agent as the dashboard shows it.
type ServerStatus struct {
	Name   string          `json:"name"`
	URL    string          `json:"url"`
	Online bool            `json:"online"`
	Error  string          `json:"error,omitempty"`
	Status json.RawMessage `json:"status,omitempty"` // the agent's /v1/status
}

// agent looks up a server by name and returns a client for it.
func (a *App) agent(name string) (*AgentEntry, *agentClient, error) {
	s, err := loadSettings()
	if err != nil {
		return nil, nil, err
	}
	for i := range s.Agents {
		if s.Agents[i].Name == name {
			c, err := clientFor(s, s.Agents[i].ServerName)
			return &s.Agents[i], c, err
		}
	}
	return nil, nil, fmt.Errorf("no server named %q", name)
}

func (a *App) agentCall(name, method, path string, out any) error {
	ag, c, err := a.agent(name)
	if err != nil {
		return err
	}
	return c.call(a.ctx, method, strings.TrimRight(ag.URL, "/")+path, out)
}

// Servers fetches the status of every configured agent in parallel.
func (a *App) Servers() ([]ServerStatus, error) {
	s, err := loadSettings()
	if err != nil {
		return nil, err
	}
	out := make([]ServerStatus, len(s.Agents))
	var wg sync.WaitGroup
	for i, ag := range s.Agents {
		wg.Add(1)
		go func(i int, ag AgentEntry) {
			defer wg.Done()
			st := ServerStatus{Name: ag.Name, URL: ag.URL}
			c, err := clientFor(s, ag.ServerName)
			var raw json.RawMessage
			if err == nil {
				err = c.call(a.ctx, http.MethodGet, strings.TrimRight(ag.URL, "/")+"/v1/status", &raw)
			}
			if err != nil {
				st.Error = err.Error()
			} else {
				st.Online, st.Status = true, raw
			}
			out[i] = st
		}(i, ag)
	}
	wg.Wait()
	return out, nil
}

// RunJob starts a job on one server ("Back up now").
func (a *App) RunJob(server, jobID string) error {
	return a.agentCall(server, http.MethodPost, "/v1/jobs/"+jobID+"/run", nil)
}

// AgentUpdate returns one agent's update status.
func (a *App) AgentUpdate(server string) (json.RawMessage, error) {
	var raw json.RawMessage
	err := a.agentCall(server, http.MethodGet, "/v1/update", &raw)
	return raw, err
}

// UpdateAgentNow tells an agent to install the newest release right away.
func (a *App) UpdateAgentNow(server string) error {
	return a.agentCall(server, http.MethodPost, "/v1/update", nil)
}

// AddServer adds an agent that was installed by hand.
func (a *App) AddServer(name, url string) error {
	return updateSettings(func(s *Settings) error {
		s.Agents = append(s.Agents, AgentEntry{Name: name, URL: url})
		return nil
	})
}

// RemoveServer forgets a server (it keeps running and backing up).
func (a *App) RemoveServer(name string) error {
	return updateSettings(func(s *Settings) error {
		out := s.Agents[:0]
		for _, ag := range s.Agents {
			if ag.Name != name {
				out = append(out, ag)
			}
		}
		s.Agents = out
		return nil
	})
}

// s3Targets returns every configured target with its secret, for agent
// configs and for the key bundle.
func (a *App) s3Targets(v *vault.Vault, s *Settings) ([]config.S3Target, error) {
	var out []config.S3Target
	for _, t := range s.Targets {
		st, err := t.S3Target(v)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

func writeFile(dir, name string, data []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name), data, 0o600)
}
