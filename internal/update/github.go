package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Repo is where releases are published.
const Repo = "VaultForge-home/VaultForge"

// Release is the subset of a GitHub release we use.
type Release struct {
	Tag         string    `json:"tag_name"`
	Prerelease  bool      `json:"prerelease"`
	Draft       bool      `json:"draft"`
	PublishedAt time.Time `json:"published_at"`
}

// Client checks GitHub for releases. Fields are overridable for tests.
type Client struct {
	HTTP      *http.Client
	APIBase   string // https://api.github.com
	DLBase    string // https://github.com
	PublicKey string // base64 Ed25519; defaults to the compiled-in key
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 10 * time.Minute}
}

func (c *Client) api() string {
	if c.APIBase != "" {
		return c.APIBase
	}
	return "https://api.github.com"
}

func (c *Client) dl() string {
	if c.DLBase != "" {
		return c.DLBase
	}
	return "https://github.com"
}

func (c *Client) key() string {
	if c.PublicKey != "" {
		return c.PublicKey
	}
	return PublicKey
}

func (c *Client) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "vaultforge-updater")
	resp, err := c.http().Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	return resp, nil
}

// Latest returns the newest published release; pre-releases only if beta.
func (c *Client) Latest(ctx context.Context, beta bool) (*Release, error) {
	resp, err := c.get(ctx, fmt.Sprintf("%s/repos/%s/releases?per_page=20", c.api(), Repo))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var rels []Release
	if err := json.NewDecoder(resp.Body).Decode(&rels); err != nil {
		return nil, err
	}
	var best *Release
	for i := range rels {
		r := &rels[i]
		if r.Draft || (r.Prerelease && !beta) {
			continue
		}
		if best == nil || Newer(r.Tag, best.Tag) {
			best = r
		}
	}
	if best == nil {
		return nil, fmt.Errorf("no releases published yet")
	}
	return best, nil
}

// Manifest downloads and verifies a release's signed manifest.
func (c *Client) Manifest(ctx context.Context, tag string) (*Manifest, error) {
	data, err := c.small(ctx, tag, "manifest.json")
	if err != nil {
		return nil, err
	}
	sig, err := c.small(ctx, tag, "manifest.json.sig")
	if err != nil {
		return nil, err
	}
	m, err := ParseManifest(data, string(sig), c.key())
	if err != nil {
		return nil, err
	}
	if m.Version != tag {
		return nil, fmt.Errorf("manifest is for %s, not %s", m.Version, tag)
	}
	return m, nil
}

func (c *Client) small(ctx context.Context, tag, name string) ([]byte, error) {
	resp, err := c.get(ctx, fmt.Sprintf("%s/%s/releases/download/%s/%s", c.dl(), Repo, tag, name))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

// Download fetches one asset into dir and checks it against the manifest.
// It returns the path of the verified file.
func (c *Client) Download(ctx context.Context, m *Manifest, asset, dir string) (string, error) {
	want, ok := m.Assets[asset]
	if !ok {
		return "", fmt.Errorf("release %s has no %s", m.Version, asset)
	}
	resp, err := c.get(ctx, fmt.Sprintf("%s/%s/releases/download/%s/%s", c.dl(), Repo, m.Version, asset))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	out := filepath.Join(dir, asset+".download")
	f, err := os.OpenFile(out, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(out)
		return "", err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		os.Remove(out)
		return "", fmt.Errorf("%s: checksum mismatch (got %s, manifest says %s)", asset, got[:12], want[:12])
	}
	return out, nil
}
