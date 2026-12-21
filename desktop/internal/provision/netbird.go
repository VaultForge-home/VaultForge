package provision

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// NetBird talks to a (self-hosted) NetBird management API with a personal
// access token. It only creates one-time setup keys and looks up peers.
type NetBird struct {
	BaseURL string // https://vpn.hardynetworks.net
	Token   string
	HTTP    *http.Client
}

// Peer is a machine on the NetBird network.
type Peer struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Hostname  string `json:"hostname"`
	IP        string `json:"ip"`
	Connected bool   `json:"connected"`
}

func (n *NetBird) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(n.BaseURL, "/")+"/api"+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Token "+n.Token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c := n.HTTP
	if c == nil {
		c = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("NetBird %s %s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(data)))
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

// GroupID finds a group by name ("" means no group).
func (n *NetBird) GroupID(ctx context.Context, name string) (string, error) {
	if name == "" {
		return "", nil
	}
	var groups []struct{ ID, Name string }
	if err := n.do(ctx, http.MethodGet, "/groups", nil, &groups); err != nil {
		return "", err
	}
	for _, g := range groups {
		if g.Name == name {
			return g.ID, nil
		}
	}
	var created struct{ ID string }
	if err := n.do(ctx, http.MethodPost, "/groups", map[string]any{"name": name}, &created); err != nil {
		return "", err
	}
	return created.ID, nil
}

// SetupKey creates a single-use key that expires in an hour.
func (n *NetBird) SetupKey(ctx context.Context, server, group string) (string, error) {
	var groups []string
	if group != "" {
		id, err := n.GroupID(ctx, group)
		if err != nil {
			return "", err
		}
		groups = []string{id}
	}
	var out struct {
		Key string `json:"key"`
	}
	err := n.do(ctx, http.MethodPost, "/setup-keys", map[string]any{
		"name":        "VaultForge install " + server,
		"type":        "one-off",
		"expires_in":  3600,
		"auto_groups": groups,
		"usage_limit": 1,
		"ephemeral":   false,
	}, &out)
	if err != nil {
		return "", err
	}
	if out.Key == "" {
		return "", fmt.Errorf("NetBird returned no key")
	}
	return out.Key, nil
}

// RecoveryKey creates a reusable, ephemeral setup key for recovery
// consoles. Ephemeral peers are removed by NetBird once they go offline,
// so old recovery sessions never pile up.
func (n *NetBird) RecoveryKey(ctx context.Context, group string, validDays int) (string, error) {
	id, err := n.GroupID(ctx, group)
	if err != nil {
		return "", err
	}
	var out struct {
		Key string `json:"key"`
	}
	err = n.do(ctx, http.MethodPost, "/setup-keys", map[string]any{
		"name":        "VaultForge recovery ISO " + time.Now().Format("2006-01-02"),
		"type":        "reusable",
		"expires_in":  validDays * 86400,
		"auto_groups": []string{id},
		"usage_limit": 0,
		"ephemeral":   true,
	}, &out)
	if err != nil {
		return "", err
	}
	if out.Key == "" {
		return "", fmt.Errorf("NetBird returned no key")
	}
	return out.Key, nil
}

// Peers lists all peers.
func (n *NetBird) Peers(ctx context.Context) ([]Peer, error) {
	var ps []Peer
	return ps, n.do(ctx, http.MethodGet, "/peers", nil, &ps)
}

// FindPeer returns the peer whose name or hostname matches.
func (n *NetBird) FindPeer(ctx context.Context, name string) (*Peer, error) {
	ps, err := n.Peers(ctx)
	if err != nil {
		return nil, err
	}
	for i := range ps {
		if strings.EqualFold(ps[i].Name, name) || strings.EqualFold(ps[i].Hostname, name) {
			return &ps[i], nil
		}
	}
	return nil, nil
}

// DeletePeer removes a peer (used when a lost server is rebuilt).
func (n *NetBird) DeletePeer(ctx context.Context, id string) error {
	return n.do(ctx, http.MethodDelete, "/peers/"+id, nil, nil)
}
