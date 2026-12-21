package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// EnableImage adds the weekly disk image job to a server, waits for its
// agent to restart, then starts the first image.
func (a *App) EnableImage(server string) (map[string]any, error) {
	ag, c, err := a.agent(server)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	b, _ := json.Marshal(map[string]any{})
	if err := c.callBody(a.ctx, http.MethodPost, strings.TrimRight(ag.URL, "/")+"/v1/image-job", bytes.NewReader(b), &out); err != nil {
		return nil, err
	}
	go func() {
		time.Sleep(3 * time.Second)
		for i := 0; i < 60; i++ {
			if a.agentCall(server, http.MethodGet, "/v1/status", nil) == nil {
				_ = a.RunJob(server, "weekly-image")
				return
			}
			time.Sleep(5 * time.Second)
		}
	}()
	return out, nil
}
