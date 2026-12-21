package recovery

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"filippo.io/age"

	"github.com/VaultForge-home/vaultforge/internal/config"
)

// ConsoleName is the certificate name of every recovery console. The app
// connects to a console by NetBird IP and checks this name.
const ConsoleName = "recovery.agents.vaultforge"

// Config is everything a recovery console needs, sealed with the master
// passphrase and written into the ISO's slot by the desktop app.
type Config struct {
	Created    time.Time         `json:"created"`
	NetBirdURL string            `json:"netbird_url"`
	SetupKey   string            `json:"setup_key"` // reusable, ephemeral, "recovery" group
	Targets    []config.S3Target `json:"targets"`
	Servers    map[string]string `json:"servers"` // name -> restic encryption key
	CACert     string            `json:"ca_cert"` // the app's CA: trusted for client certs
	Cert       string            `json:"cert"`    // console server cert (ConsoleName)
	Key        string            `json:"key"`
}

// Seal encrypts a config with the master passphrase (age, scrypt).
func Seal(c Config, passphrase string) ([]byte, error) {
	if len(passphrase) < 12 {
		return nil, fmt.Errorf("master passphrase must be at least 12 characters")
	}
	r, err := age.NewScryptRecipient(passphrase)
	if err != nil {
		return nil, err
	}
	if c.Created.IsZero() {
		c.Created = time.Now().UTC()
	}
	plain, err := json.Marshal(c)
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

// Unseal decrypts a config.
func Unseal(data []byte, passphrase string) (*Config, error) {
	id, err := age.NewScryptIdentity(passphrase)
	if err != nil {
		return nil, err
	}
	r, err := age.Decrypt(bytes.NewReader(data), id)
	if err != nil {
		return nil, fmt.Errorf("wrong passphrase")
	}
	plain, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	var c Config
	return &c, json.Unmarshal(plain, &c)
}
