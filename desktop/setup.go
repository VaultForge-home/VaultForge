package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/VaultForge-home/vaultforge/desktop/internal/provision"
	"github.com/VaultForge-home/vaultforge/desktop/internal/vault"
	"github.com/VaultForge-home/vaultforge/internal/storage"
	"github.com/VaultForge-home/vaultforge/internal/update"
)

// SetupInfo is what the Settings and Add server pages need.
type SetupInfo struct {
	NetBirdURL    string   `json:"netbird_url"`
	NetBirdGroup  string   `json:"netbird_group"`
	HasToken      bool     `json:"has_token"`
	HasPassphrase bool     `json:"has_passphrase"`
	Targets       []Target `json:"targets"`
	Ready         bool     `json:"ready"`   // enough to install a server
	Missing       []string `json:"missing"` // what is still needed
}

// Setup reports the app's configuration (no secrets).
func (a *App) Setup() (SetupInfo, error) {
	s, err := loadSettings()
	if err != nil {
		return SetupInfo{}, err
	}
	v, err := vault.Default()
	if err != nil {
		return SetupInfo{}, err
	}
	info := SetupInfo{NetBirdURL: s.NetBirdURL, NetBirdGroup: s.NetBirdGroup, Targets: s.Targets,
		HasToken: v.Has("netbird_token"), HasPassphrase: v.Has("master_passphrase")}
	if info.NetBirdURL == "" || !info.HasToken {
		info.Missing = append(info.Missing, "NetBird address and access token")
	}
	if len(s.Targets) == 0 {
		info.Missing = append(info.Missing, "an S3 storage target")
	}
	if !info.HasPassphrase {
		info.Missing = append(info.Missing, "a master passphrase")
	}
	info.Ready = len(info.Missing) == 0
	return info, nil
}

// SaveNetBird stores the NetBird management address, group and token.
// An empty token keeps the stored one.
func (a *App) SaveNetBird(url, group, token string) error {
	url = strings.TrimRight(strings.TrimSpace(url), "/")
	if !strings.HasPrefix(url, "https://") {
		return errors.New("NetBird address must start with https://")
	}
	v, err := vault.Default()
	if err != nil {
		return err
	}
	if token = strings.TrimSpace(token); token != "" {
		nb := &provision.NetBird{BaseURL: url, Token: token}
		ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		defer cancel()
		if _, err := nb.Peers(ctx); err != nil {
			return fmt.Errorf("could not log in to NetBird with that token: %w", err)
		}
		if err := v.Set("netbird_token", token); err != nil {
			return err
		}
	}
	return updateSettings(func(s *Settings) error {
		s.NetBirdURL, s.NetBirdGroup = url, strings.TrimSpace(group)
		return nil
	})
}

// SavePassphrase sets the master passphrase that encrypts the key bundle.
func (a *App) SavePassphrase(p string) error {
	if len(p) < 12 {
		return errors.New("use at least 12 characters (a few random words works well)")
	}
	v, err := vault.Default()
	if err != nil {
		return err
	}
	if err := v.Set("master_passphrase", p); err != nil {
		return err
	}
	return a.uploadBundle()
}

// TargetInput is a storage target as entered in the app.
type TargetInput struct {
	Target
	SecretKey string `json:"secret_key"` // empty = keep the stored one
}

// SaveTarget adds or replaces an S3 target after testing it.
func (a *App) SaveTarget(in TargetInput) error {
	if err := provision.ValidName(in.Name); err != nil {
		return err
	}
	in.Endpoint = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(in.Endpoint), "https://"), "http://")
	if in.Region == "" {
		in.Region = "us-east-1"
	}
	v, err := vault.Default()
	if err != nil {
		return err
	}
	secret := in.SecretKey
	if secret == "" {
		secret, _ = v.Get("s3:" + in.Name)
	}
	t, _ := in.Target.S3Target(v)
	t.SecretKey = secret
	b, err := storage.NewS3(t)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
	defer cancel()
	if err := b.TestBucket(ctx); err != nil {
		return fmt.Errorf("could not reach %s/%s from this PC: %w", in.Endpoint, in.Bucket, err)
	}
	if err := v.Set("s3:"+in.Name, secret); err != nil {
		return err
	}
	return updateSettings(func(s *Settings) error {
		out := s.Targets[:0]
		for _, x := range s.Targets {
			if x.Name != in.Name {
				out = append(out, x)
			}
		}
		s.Targets = append(out, in.Target)
		return nil
	})
}

// ---- installing a server ----

// InstallRequest comes from the Add server page.
type InstallRequest struct {
	Name        string `json:"name"`
	Host        string `json:"host"`
	User        string `json:"user"`
	Password    string `json:"password"`
	KeyPEM      string `json:"key_pem"`
	Fingerprint string `json:"fingerprint"`
	Plan        string `json:"plan"`
}

// InstallEvent is sent to the page as the install runs ("install" event).
type InstallEvent struct {
	Step      int    `json:"step"`
	Label     string `json:"label"`
	Done      bool   `json:"done"`
	Error     string `json:"error,omitempty"`
	ResticKey string `json:"restic_key,omitempty"` // shown once at the end
	Server    string `json:"server"`
}

func (a *App) emit(e InstallEvent) {
	if a.ctx != nil {
		wruntime.EventsEmit(a.ctx, "install", e)
	}
}

// ProbeHost returns the SSH fingerprint for the user to confirm.
func (a *App) ProbeHost(host string) (string, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 20*time.Second)
	defer cancel()
	return provision.Fingerprint(ctx, strings.TrimSpace(host))
}

func randomKey() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// prepare builds the install plan and stores the new server's secrets.
func (a *App) prepare(name, plan, mode string) (*provision.Plan, *provision.NetBird, error) {
	if err := provision.ValidName(name); err != nil {
		return nil, nil, err
	}
	info, err := a.Setup()
	if err != nil {
		return nil, nil, err
	}
	if !info.Ready {
		return nil, nil, fmt.Errorf("finish setup first: %s", strings.Join(info.Missing, ", "))
	}
	s, _ := loadSettings()
	if mode == "install" {
		for _, ag := range s.Agents {
			if ag.Name == name {
				return nil, nil, fmt.Errorf("a server named %s already exists", name)
			}
		}
	}
	v, err := vault.Default()
	if err != nil {
		return nil, nil, err
	}
	ca, err := loadCA(v, s)
	if err != nil {
		return nil, nil, err
	}
	certPEM, keyPEM, err := ca.IssueAgent(name)
	if err != nil {
		return nil, nil, err
	}
	ts, err := a.s3Targets(v, s)
	if err != nil {
		return nil, nil, err
	}
	// A rebuild reuses the lost server's config when the app has it.
	var cfg []byte
	if stored, _ := v.Get("config:" + name); mode == "rebuild" && stored != "" {
		cfg = []byte(stored)
	} else if cfg, err = provision.BuildConfig(name, provision.BackupPlan(plan), ts); err != nil {
		return nil, nil, err
	}

	// The newest signed release, verified like an update.
	uc := &update.Client{}
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	rel, err := uc.Latest(ctx, false)
	if err != nil {
		return nil, nil, fmt.Errorf("find agent release: %w", err)
	}
	man, err := uc.Manifest(ctx, rel.Tag)
	if err != nil {
		return nil, nil, err
	}

	// Rebuilds reuse the lost server's encryption key; installs get a new one.
	resticKey, _ := v.Get("restic:" + name)
	if mode == "install" || resticKey == "" {
		resticKey = randomKey()
	}
	token, _ := v.Get("netbird_token")
	nb := &provision.NetBird{BaseURL: s.NetBirdURL, Token: token}
	setupKey, err := nb.SetupKey(ctx, name, s.NetBirdGroup)
	if err != nil {
		return nil, nil, err
	}
	if err := v.Set("restic:"+name, resticKey); err != nil {
		return nil, nil, err
	}
	if err := v.Set("config:"+name, string(cfg)); err != nil {
		return nil, nil, err
	}
	return &provision.Plan{
		Name: name, Mode: mode, ManagementURL: s.NetBirdURL, SetupKey: setupKey, Version: rel.Tag,
		AgentSHA256: map[string]string{
			"amd64": man.Assets["vaultforge-agent-linux-amd64"],
			"arm64": man.Assets["vaultforge-agent-linux-arm64"],
		},
		CACertPEM: ca.CertPEM, AgentCertPEM: certPEM, AgentKeyPEM: keyPEM, ResticKey: resticKey, Config: cfg,
	}, nb, nil
}

// InstallServer installs over SSH. Progress arrives as "install" events.
func (a *App) InstallServer(req InstallRequest) error {
	if req.User == "" {
		req.User = "root"
	}
	if req.Plan == "" {
		req.Plan = string(provision.PlanRecommended)
	}
	plan, nb, err := a.prepare(req.Name, req.Plan, "install")
	if err != nil {
		return err
	}
	script, err := provision.Script(*plan)
	if err != nil {
		return err
	}
	go a.runInstall(req, plan, nb, script)
	return nil
}

func (a *App) runInstall(req InstallRequest, plan *provision.Plan, nb *provision.NetBird, script string) {
	ctx, cancel := context.WithTimeout(a.ctx, 45*time.Minute)
	defer cancel()
	a.emit(InstallEvent{Server: req.Name, Step: 0, Label: "Connecting over SSH"})
	var nbIP string
	err := provision.RunScript(ctx, provision.SSHTarget{
		Host: req.Host, User: req.User, Password: req.Password, KeyPEM: req.KeyPEM, Fingerprint: req.Fingerprint,
	}, script, func(line string) {
		switch {
		case strings.HasPrefix(line, "VF-STEP "):
			f := strings.SplitN(strings.TrimPrefix(line, "VF-STEP "), " ", 2)
			var n int
			fmt.Sscan(f[0], &n)
			if len(f) == 2 {
				a.emit(InstallEvent{Server: req.Name, Step: n, Label: f[1]})
			}
		case strings.HasPrefix(line, "VF-IP "):
			nbIP = strings.TrimSpace(strings.TrimPrefix(line, "VF-IP "))
		}
	})
	if err != nil {
		a.emit(InstallEvent{Server: req.Name, Error: err.Error()})
		return
	}
	a.finishInstall(ctx, req.Name, req.Host, nbIP, plan.ResticKey)
}

// OneLineInstall returns a command to paste on the server as root, then
// waits in the background for the server to join NetBird and answer.
func (a *App) OneLineInstall(name, plan string) (string, error) {
	if plan == "" {
		plan = string(provision.PlanRecommended)
	}
	p, nb, err := a.prepare(name, plan, "install")
	if err != nil {
		return "", err
	}
	script, err := provision.Script(*p)
	if err != nil {
		return "", err
	}
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 2*time.Hour)
		defer cancel()
		a.emit(InstallEvent{Server: name, Step: 0, Label: "Waiting for the command to run on the server"})
		for {
			select {
			case <-ctx.Done():
				a.emit(InstallEvent{Server: name, Error: "the server did not join NetBird within 2 hours"})
				return
			case <-time.After(10 * time.Second):
			}
			peer, err := nb.FindPeer(ctx, name)
			if err != nil || peer == nil || !peer.Connected {
				continue
			}
			a.emit(InstallEvent{Server: name, Step: 1, Label: "Server joined NetBird (" + peer.IP + ")"})
			// give the script time to start the service
			if a.waitForAgent(ctx, name, peer.IP, 15*time.Minute) == nil {
				a.finishInstall(ctx, name, "", peer.IP, p.ResticKey)
				return
			}
		}
	}()
	return provision.OneLiner(script), nil
}

func (a *App) waitForAgent(ctx context.Context, name, ip string, d time.Duration) error {
	s, _ := loadSettings()
	c, err := clientFor(s, name+provision.AgentDomain)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if err := c.call(ctx, http.MethodGet, "https://"+ip+":7420/v1/status", nil); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	return errors.New("agent did not answer")
}

// finishInstall registers the server, backs up the keys and runs the first backup.
func (a *App) finishInstall(ctx context.Context, name, host, ip, resticKey string) {
	fail := func(err error) { a.emit(InstallEvent{Server: name, Error: err.Error()}) }
	if ip == "" {
		fail(errors.New("the install did not report a NetBird IP"))
		return
	}
	a.emit(InstallEvent{Server: name, Step: 7, Label: "Connecting to the agent"})
	if err := a.waitForAgent(ctx, name, ip, 3*time.Minute); err != nil {
		fail(err)
		return
	}
	err := updateSettings(func(s *Settings) error {
		out := s.Agents[:0]
		for _, ag := range s.Agents {
			if ag.Name != name {
				out = append(out, ag)
			}
		}
		s.Agents = append(out, AgentEntry{Name: name, URL: "https://" + ip + ":7420", ServerName: name + provision.AgentDomain, Host: host})
		return nil
	})
	if err != nil {
		fail(err)
		return
	}
	a.emit(InstallEvent{Server: name, Step: 8, Label: "Saving the encryption key to the key bundle"})
	if err := a.uploadBundle(); err != nil {
		fail(fmt.Errorf("server installed, but the key bundle upload failed: %w", err))
		return
	}
	a.emit(InstallEvent{Server: name, Step: 9, Label: "Running the first backup"})
	if err := a.RunJob(name, "nightly-files"); err != nil {
		fail(err)
		return
	}
	if err := a.waitJob(ctx, name, "nightly-files"); err != nil {
		fail(err)
		return
	}
	a.emit(InstallEvent{Server: name, Step: 10, Label: "Protected", Done: true, ResticKey: resticKey})
}

// waitJob polls until a job finishes and reports its result.
func (a *App) waitJob(ctx context.Context, server, job string) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
		var st struct {
			Jobs []struct {
				ID      string `json:"id"`
				Running bool   `json:"running"`
				Last    *struct {
					Status  string `json:"status"`
					Message string `json:"message"`
				} `json:"last"`
			} `json:"jobs"`
		}
		if err := a.agentCall(server, http.MethodGet, "/v1/status", &st); err != nil {
			continue
		}
		for _, j := range st.Jobs {
			if j.ID != job || j.Running {
				continue
			}
			if j.Last == nil {
				break
			}
			if j.Last.Status == "failed" {
				return fmt.Errorf("first backup failed: %s", j.Last.Message)
			}
			return nil
		}
	}
}

// ---- key bundle ----

// uploadBundle seals every server's secrets with the master passphrase and
// stores the result in every S3 target.
func (a *App) uploadBundle() error {
	v, err := vault.Default()
	if err != nil {
		return err
	}
	pass, _ := v.Get("master_passphrase")
	if pass == "" {
		return nil // nothing to do until a passphrase is set
	}
	s, err := loadSettings()
	if err != nil {
		return err
	}
	ca, err := loadCA(v, s)
	if err != nil {
		return err
	}
	caKey, _ := v.Get("ca_key")
	b := provision.Bundle{CACert: string(ca.CertPEM), CAKey: caKey, Servers: map[string]provision.ServerSecrets{}}
	for _, k := range v.Keys("restic:") {
		name := strings.TrimPrefix(k, "restic:")
		key, _ := v.Get(k)
		cfg, _ := v.Get("config:" + name)
		b.Servers[name] = provision.ServerSecrets{ResticKey: key, Config: cfg}
	}
	sealed, err := provision.Seal(b, pass)
	if err != nil {
		return err
	}
	ts, err := a.s3Targets(v, s)
	if err != nil {
		return err
	}
	var errs []string
	for _, t := range ts {
		bk, err := storage.NewS3(t)
		if err == nil {
			ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
			err = bk.PutOverwrite(ctx, provision.BundleKey, bytes.NewReader(sealed), int64(len(sealed)))
			cancel()
		}
		if err != nil {
			errs = append(errs, t.Name+": "+err.Error())
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// RecoverKeys downloads the key bundle from a target and imports it, for a
// new PC: the CA, and every server's encryption key and config.
func (a *App) RecoverKeys(target, passphrase string) (int, error) {
	v, err := vault.Default()
	if err != nil {
		return 0, err
	}
	s, err := loadSettings()
	if err != nil {
		return 0, err
	}
	ts, err := a.s3Targets(v, s)
	if err != nil {
		return 0, err
	}
	for _, t := range ts {
		if t.Name != target {
			continue
		}
		bk, err := storage.NewS3(t)
		if err != nil {
			return 0, err
		}
		ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
		defer cancel()
		data, err := bk.Get(ctx, provision.BundleKey)
		if err != nil {
			return 0, err
		}
		b, err := provision.Open(data, passphrase)
		if err != nil {
			return 0, err
		}
		for name, sec := range b.Servers {
			v.Set("restic:"+name, sec.ResticKey)
			v.Set("config:"+name, sec.Config)
		}
		if b.CAKey != "" {
			if _, err := provision.LoadCA([]byte(b.CACert), []byte(b.CAKey)); err == nil {
				v.Set("ca_key", b.CAKey)
				v.Delete("client_cert")
				v.Delete("client_key")
				dir, _ := appDir()
				writeFile(dir, "ca.crt", []byte(b.CACert))
			}
		}
		v.Set("master_passphrase", passphrase)
		resetClients()
		return len(b.Servers), nil
	}
	return 0, fmt.Errorf("no target named %s", target)
}
