// Package vault stores the app's secrets (NetBird token, S3 keys, each
// server's backup encryption key, the master passphrase) in one file.
// On Windows every value is encrypted with DPAPI, so only this Windows user
// on this PC can read it. Elsewhere the file is readable by the user only.
package vault

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Vault is a small key/value store of protected secrets.
type Vault struct {
	path string
	mu   sync.Mutex
}

// Open uses path (created on first write).
func Open(path string) *Vault { return &Vault{path: path} }

// Default is %APPDATA%\VaultForge\vault.json.
func Default() (*Vault, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return Open(filepath.Join(dir, "VaultForge", "vault.json")), nil
}

func (v *Vault) load() (map[string]string, error) {
	m := map[string]string{}
	b, err := os.ReadFile(v.path)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	return m, json.Unmarshal(b, &m)
}

func (v *Vault) save(m map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(v.path), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(m, "", " ")
	tmp := v.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, v.path)
}

// Set stores a secret.
func (v *Vault) Set(key, value string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	m, err := v.load()
	if err != nil {
		return err
	}
	enc, err := protect([]byte(value))
	if err != nil {
		return err
	}
	m[key] = base64.StdEncoding.EncodeToString(enc)
	return v.save(m)
}

// Get returns a secret, or "" if it is not set.
func (v *Vault) Get(key string) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	m, err := v.load()
	if err != nil {
		return "", err
	}
	s, ok := m[key]
	if !ok {
		return "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return "", err
	}
	out, err := unprotect(raw)
	return string(out), err
}

// Has reports whether a secret is set.
func (v *Vault) Has(key string) bool {
	s, err := v.Get(key)
	return err == nil && s != ""
}

// Delete removes a secret.
func (v *Vault) Delete(key string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	m, err := v.load()
	if err != nil {
		return err
	}
	delete(m, key)
	return v.save(m)
}

// Keys lists stored keys with the given prefix.
func (v *Vault) Keys(prefix string) []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	m, _ := v.load()
	var out []string
	for k := range m {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}
