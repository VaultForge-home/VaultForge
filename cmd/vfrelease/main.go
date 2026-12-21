// Command vfrelease creates and signs release manifests. Used by CI.
//
//	vfrelease keygen                      # print a new key pair
//	vfrelease manifest -version v0.2.0 DIR # write DIR/manifest.json
//	vfrelease sign DIR/manifest.json       # uses $VF_SIGNING_KEY, writes .sig
//	vfrelease verify DIR/manifest.json     # checks against the built-in key
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/VaultForge-home/vaultforge/internal/update"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "keygen":
		err = keygen()
	case "manifest":
		fs := flag.NewFlagSet("manifest", flag.ExitOnError)
		version := fs.String("version", "", "release tag, e.g. v0.2.0")
		fs.Parse(os.Args[2:])
		if *version == "" || fs.NArg() != 1 {
			usage()
		}
		err = manifest(*version, fs.Arg(0))
	case "sign":
		if len(os.Args) != 3 {
			usage()
		}
		err = sign(os.Args[2])
	case "verify":
		if len(os.Args) != 3 {
			usage()
		}
		err = verify(os.Args[2])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "vfrelease:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: vfrelease keygen | manifest -version vX.Y.Z DIR | sign FILE | verify FILE")
	os.Exit(2)
}

func keygen() error {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	fmt.Println("public  (put in internal/update/pubkey.go):", base64.StdEncoding.EncodeToString(pub))
	fmt.Println("private (GitHub secret VF_SIGNING_KEY):     ", base64.StdEncoding.EncodeToString(priv.Seed()))
	return nil
}

func manifest(version, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	m := update.Manifest{Version: version, Assets: map[string]string{}}
	var names []string
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), "manifest.json") {
			continue
		}
		sum, err := update.FileSHA256(filepath.Join(dir, e.Name()))
		if err != nil {
			return err
		}
		m.Assets[e.Name()] = sum
		names = append(names, e.Name())
	}
	if len(names) == 0 {
		return fmt.Errorf("no files in %s", dir)
	}
	sort.Strings(names)
	b, _ := json.MarshalIndent(m, "", "  ")
	fmt.Println("manifest:", strings.Join(names, ", "))
	return os.WriteFile(filepath.Join(dir, "manifest.json"), b, 0o644)
}

func sign(file string) error {
	key := os.Getenv("VF_SIGNING_KEY")
	if key == "" {
		return fmt.Errorf("VF_SIGNING_KEY is not set; add it as a GitHub Actions secret (see docs/releases.md)")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	sig, err := update.Sign(data, key)
	if err != nil {
		return err
	}
	if err := os.WriteFile(file+".sig", []byte(sig+"\n"), 0o644); err != nil {
		return err
	}
	// Refuse to publish something the shipped binaries would reject.
	return update.Verify(data, sig, update.PublicKey)
}

func verify(file string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	sig, err := os.ReadFile(file + ".sig")
	if err != nil {
		return err
	}
	if err := update.Verify(data, string(sig), update.PublicKey); err != nil {
		return err
	}
	fmt.Println("OK: signed with the VaultForge release key")
	return nil
}
