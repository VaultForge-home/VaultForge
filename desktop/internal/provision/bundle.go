package provision

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"filippo.io/age"
)

// BundleKey is where the encrypted key bundle lives in each S3 bucket.
const BundleKey = "_vaultforge/keys.age"

// ServerSecrets is what it takes to restore or rebuild one server.
type ServerSecrets struct {
	ResticKey string `json:"restic_key"`
	Config    string `json:"config"` // the agent's vaultforge.yaml
}

// Bundle is every server's secrets plus the app's CA, encrypted with the
// master passphrase (age, scrypt). With the passphrase and access to the
// bucket, a brand-new PC can restore every server.
type Bundle struct {
	Updated time.Time                `json:"updated"`
	CACert  string                   `json:"ca_cert"`
	CAKey   string                   `json:"ca_key"`
	Servers map[string]ServerSecrets `json:"servers"`
}

// Seal encrypts a bundle.
func Seal(b Bundle, passphrase string) ([]byte, error) {
	if len(passphrase) < 12 {
		return nil, fmt.Errorf("master passphrase must be at least 12 characters")
	}
	r, err := age.NewScryptRecipient(passphrase)
	if err != nil {
		return nil, err
	}
	b.Updated = time.Now().UTC()
	plain, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	w, err := age.Encrypt(&out, r)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(plain); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Open decrypts a bundle.
func Open(data []byte, passphrase string) (*Bundle, error) {
	id, err := age.NewScryptIdentity(passphrase)
	if err != nil {
		return nil, err
	}
	r, err := age.Decrypt(bytes.NewReader(data), id)
	if err != nil {
		return nil, fmt.Errorf("wrong passphrase or damaged bundle: %w", err)
	}
	plain, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	var b Bundle
	return &b, json.Unmarshal(plain, &b)
}
