// Package update finds, verifies and installs new VaultForge releases.
//
// Every GitHub release carries manifest.json (version + SHA-256 of each
// asset) and manifest.json.sig, an Ed25519 signature made in CI with the
// release key. Agents and the desktop app only install a file whose hash is
// listed in a manifest signed by the key compiled into them, so a tampered
// download or a hijacked release page cannot push code to your servers.
package update

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// Manifest lists a release's assets and their hashes.
type Manifest struct {
	Version string            `json:"version"` // e.g. "v0.2.0"
	Assets  map[string]string `json:"assets"`  // file name -> hex sha256
}

// Verify checks sig (base64) over data with the given public key (base64).
func Verify(data []byte, sigB64, pubB64 string) error {
	pub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubB64))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("bad public key")
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigB64))
	if err != nil {
		return fmt.Errorf("bad signature encoding: %w", err)
	}
	if !ed25519.Verify(pub, data, sig) {
		return errors.New("signature does not match the VaultForge release key")
	}
	return nil
}

// Sign signs data with a base64 Ed25519 seed (32 bytes) or private key (64 bytes).
func Sign(data []byte, keyB64 string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(keyB64))
	if err != nil {
		return "", err
	}
	var priv ed25519.PrivateKey
	switch len(raw) {
	case ed25519.SeedSize:
		priv = ed25519.NewKeyFromSeed(raw)
	case ed25519.PrivateKeySize:
		priv = raw
	default:
		return "", errors.New("signing key must be a base64 Ed25519 seed")
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, data)), nil
}

// ParseManifest verifies and decodes a signed manifest.
func ParseManifest(data []byte, sigB64, pubB64 string) (*Manifest, error) {
	if err := Verify(data, sigB64, pubB64); err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// FileSHA256 hashes a file.
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Newer reports whether version a is newer than b. Versions look like
// "v1.2.3" or "1.2.3-beta.1". Anything that is not a version (a dev build's
// commit hash) counts as 0.0.0, so dev builds update to the first release.
func Newer(a, b string) bool {
	return compare(parse(a), parse(b)) > 0
}

type ver struct {
	n   [3]int
	pre string
}

func parse(s string) ver {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	var v ver
	core, pre, _ := strings.Cut(s, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return ver{}
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return ver{}
		}
		v.n[i] = n
	}
	v.pre = pre
	return v
}

func compare(a, b ver) int {
	for i := range a.n {
		if a.n[i] != b.n[i] {
			if a.n[i] > b.n[i] {
				return 1
			}
			return -1
		}
	}
	switch {
	case a.pre == b.pre:
		return 0
	case a.pre == "": // 1.0.0 > 1.0.0-beta
		return 1
	case b.pre == "":
		return -1
	case a.pre > b.pre:
		return 1
	}
	return -1
}
