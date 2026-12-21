package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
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

// AgentUpdate returns one agent's update status (GET /v1/update).
func (a *App) AgentUpdate(agentURL string) (json.RawMessage, error) {
	c, err := a.client()
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	err = c.call(a.ctx, http.MethodGet, strings.TrimRight(agentURL, "/")+"/v1/update", &raw)
	return raw, err
}

// UpdateAgentNow tells an agent to install the newest release right away.
func (a *App) UpdateAgentNow(agentURL string) error {
	c, err := a.client()
	if err != nil {
		return err
	}
	return c.call(a.ctx, http.MethodPost, strings.TrimRight(agentURL, "/")+"/v1/update", nil)
}

func (a *App) client() (*agentClient, error) {
	s, err := loadSettings()
	if err != nil {
		return nil, err
	}
	return newAgentClient(s)
}

// ServerStatus is one agent as the dashboard shows it.
type ServerStatus struct {
	Name   string          `json:"name"`
	URL    string          `json:"url"`
	Online bool            `json:"online"`
	Error  string          `json:"error,omitempty"`
	Status json.RawMessage `json:"status,omitempty"` // the agent's /v1/status
}

// Servers fetches the status of every configured agent in parallel.
func (a *App) Servers() ([]ServerStatus, error) {
	s, err := loadSettings()
	if err != nil {
		return nil, err
	}
	c, err := newAgentClient(s)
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
			var raw json.RawMessage
			if err := c.call(a.ctx, http.MethodGet, strings.TrimRight(ag.URL, "/")+"/v1/status", &raw); err != nil {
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

// RunJob starts a job on one agent ("Back up now", "Run block backup now").
func (a *App) RunJob(agentURL, jobID string) error {
	s, err := loadSettings()
	if err != nil {
		return err
	}
	c, err := newAgentClient(s)
	if err != nil {
		return err
	}
	return c.call(a.ctx, http.MethodPost, strings.TrimRight(agentURL, "/")+"/v1/jobs/"+jobID+"/run", nil)
}

// AddServer saves a new agent to the settings file.
func (a *App) AddServer(name, url string) error {
	s, err := loadSettings()
	if err != nil {
		return err
	}
	s.Agents = append(s.Agents, AgentEntry{Name: name, URL: url})
	return saveSettings(s)
}
