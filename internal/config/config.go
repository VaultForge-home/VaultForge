// Package config loads the agent's YAML configuration.
package config

import (
	"errors"
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the whole agent configuration file (vaultforge.yaml).
type Config struct {
	// ServerName identifies this machine in the desktop app and in S3 prefixes.
	ServerName string `yaml:"server_name"`
	// DataDir holds the agent's state (job history, temp files).
	DataDir string `yaml:"data_dir"`

	API     APIConfig      `yaml:"api"`
	Local   LocalRepo      `yaml:"local"`
	Targets []S3Target     `yaml:"targets"`
	Jobs    []Job          `yaml:"jobs"`
	Restic  ResticSettings `yaml:"restic"`
	Update  UpdateConfig   `yaml:"update"`
}

// UpdateConfig controls automatic agent updates from signed GitHub releases.
type UpdateConfig struct {
	// Enabled defaults to true when the section is missing.
	Enabled *bool  `yaml:"enabled"`
	Channel string `yaml:"channel"` // "stable" (default) or "canary"
	Window  string `yaml:"window"`  // local time, default "04:00-06:00"
	Beta    bool   `yaml:"beta"`    // also install pre-releases
}

// IsEnabled applies the default.
func (u UpdateConfig) IsEnabled() bool { return u.Enabled == nil || *u.Enabled }

// APIConfig controls the management API the desktop app talks to.
type APIConfig struct {
	Listen string `yaml:"listen"` // e.g. "100.64.0.5:7420" (NetBird address)
	// mTLS: the desktop app presents a client cert signed by ClientCA.
	CertFile string `yaml:"cert_file"`
	KeyFile  string `yaml:"key_file"`
	ClientCA string `yaml:"client_ca"`
	// Insecure disables TLS. Only for local development.
	Insecure bool `yaml:"insecure"`
}

// LocalRepo is where every backup lands first. It doubles as the
// folder you download from with WinSCP (via a read-only SFTP user).
type LocalRepo struct {
	Path string `yaml:"path"` // e.g. /var/backups/vaultforge or D:\VaultForge
}

// S3Target is any S3-compatible bucket (MinIO, Garage, Cloudflare R2, B2, AWS...).
type S3Target struct {
	Name      string `yaml:"name"`
	Endpoint  string `yaml:"endpoint"` // host[:port], no scheme
	UseSSL    bool   `yaml:"use_ssl"`
	Region    string `yaml:"region"`
	Bucket    string `yaml:"bucket"`
	Prefix    string `yaml:"prefix"`
	AccessKey string `yaml:"access_key"`
	SecretKey string `yaml:"secret_key"`
	// NoDelete keeps pruned local files on the target (use with bucket lock).
	NoDelete bool `yaml:"no_delete"`
	// BandwidthLimitMbps caps upload speed; 0 = unlimited.
	BandwidthLimitMbps int `yaml:"bandwidth_limit_mbps"`
}

// ResticSettings points at the restic binary used for file snapshots.
type ResticSettings struct {
	Binary       string `yaml:"binary"`        // default "restic"
	PasswordFile string `yaml:"password_file"` // repository encryption key
}

// JobKind is what a job does.
type JobKind string

const (
	// KindFiles is an incremental, deduplicated, encrypted file snapshot.
	KindFiles JobKind = "files"
	// KindImage is a bootable whole-disk image (block level).
	KindImage JobKind = "image"
)

// Job is one scheduled (or manual-only) backup job.
type Job struct {
	ID       string   `yaml:"id"`
	Kind     JobKind  `yaml:"kind"`
	Schedule string   `yaml:"schedule"` // cron expression; empty = manual only
	Targets  []string `yaml:"targets"`  // names of S3 targets to replicate to

	// files jobs
	Paths     []string  `yaml:"paths"`
	Excludes  []string  `yaml:"excludes"`
	PreHooks  []string  `yaml:"pre_hooks"` // e.g. "mysqldump --all-databases > /var/backups/db.sql"
	PostHooks []string  `yaml:"post_hooks"`
	Retention Retention `yaml:"retention"`

	// image jobs
	Device    string `yaml:"device"`     // e.g. /dev/vda or \\.\PhysicalDrive0
	ImageMode string `yaml:"image_mode"` // "every-sector" | "skip-zero"
	Format    string `yaml:"format"`     // "qcow2" | "vmdk" | "raw"
	// Stream sends the image straight to the first target as .img.zst,
	// without a local copy. For servers without room for a full image.
	Stream     bool `yaml:"stream"`
	KeepImages int  `yaml:"keep_images"`
}

// Retention is a grandfather-father-son policy.
type Retention struct {
	Daily   int `yaml:"daily"`
	Weekly  int `yaml:"weekly"`
	Monthly int `yaml:"monthly"`
}

// Load reads and validates a config file.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

// Parse validates and fills defaults.
func Parse(b []byte) (*Config, error) {
	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if c.ServerName == "" {
		h, _ := os.Hostname()
		c.ServerName = h
	}
	if c.API.Listen == "" {
		c.API.Listen = "127.0.0.1:7420"
	}
	if c.Update.Channel == "" {
		c.Update.Channel = "stable"
	}
	if c.Update.Channel != "stable" && c.Update.Channel != "canary" {
		return nil, fmt.Errorf("update.channel must be stable or canary")
	}
	if c.Update.Window == "" {
		c.Update.Window = "04:00-06:00"
	}
	if c.Restic.Binary == "" {
		c.Restic.Binary = "restic"
	}
	if c.Local.Path == "" {
		return nil, errors.New("local.path is required: every backup is written locally first")
	}
	targets := map[string]bool{}
	for _, t := range c.Targets {
		if t.Name == "" || t.Bucket == "" || t.Endpoint == "" {
			return nil, fmt.Errorf("target %q needs name, endpoint and bucket", t.Name)
		}
		targets[t.Name] = true
	}
	seen := map[string]bool{}
	for i := range c.Jobs {
		j := &c.Jobs[i]
		if j.ID == "" {
			return nil, fmt.Errorf("job %d has no id", i)
		}
		if seen[j.ID] {
			return nil, fmt.Errorf("duplicate job id %q", j.ID)
		}
		seen[j.ID] = true
		for _, t := range j.Targets {
			if !targets[t] {
				return nil, fmt.Errorf("job %q uses unknown target %q", j.ID, t)
			}
		}
		switch j.Kind {
		case KindFiles:
			if len(j.Paths) == 0 {
				j.Paths = []string{"/"}
			}
		case KindImage:
			if j.Device == "" {
				return nil, fmt.Errorf("image job %q needs a device", j.ID)
			}
			if j.Format == "" {
				j.Format = "qcow2"
			}
			if j.Stream && len(j.Targets) == 0 {
				return nil, fmt.Errorf("image job %q streams to S3 but has no targets", j.ID)
			}
			if j.ImageMode == "" {
				j.ImageMode = "skip-zero"
			}
			if j.KeepImages == 0 {
				j.KeepImages = 3
			}
		default:
			return nil, fmt.Errorf("job %q: kind must be %q or %q", j.ID, KindFiles, KindImage)
		}
	}
	return &c, nil
}

// Save writes the config back (keeping the previous file as .bak). It is
// validated first, so a bad change never replaces a working config.
func Save(path string, c *Config) error {
	b, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	if _, err := Parse(b); err != nil {
		return fmt.Errorf("refusing to save an invalid config: %w", err)
	}
	if old, err := os.ReadFile(path); err == nil {
		if err := os.WriteFile(path+".bak", old, 0o600); err != nil {
			return err
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append([]byte("# Managed by VaultForge. Previous version: vaultforge.yaml.bak\n"), b...), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Timeout is the longest a single job may run before it is cancelled.
const Timeout = 24 * time.Hour
