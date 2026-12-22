package recovery

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"golang.org/x/term"
)

// SlotPaths are where live-boot mounts the ISO's files.
var SlotPaths = []string{"/run/live/medium/vaultforge/recovery.slot", "/lib/live/mount/medium/vaultforge/recovery.slot"}

// Console is the program on tty1 of the recovery ISO.
type Console struct {
	Out     io.Writer // the screen
	In      *os.File  // keyboard
	Version string
	Restic  string

	reader *bufio.Reader
}

func (c *Console) say(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	fmt.Fprintln(c.Out, line)
	// Also on the serial port, so automated boot tests can see progress.
	if f, err := os.OpenFile("/dev/ttyS0", os.O_WRONLY, 0); err == nil {
		fmt.Fprintln(f, "VAULTFORGE-RECOVERY: "+line)
		f.Close()
	}
}

// Run unlocks the ISO, joins NetBird and serves the app. It only returns on
// a fatal error.
func (c *Console) Run(ctx context.Context) error {
	c.banner()
	c.say("VaultForge Recovery %s", c.Version)
	c.say("%s", strings.Repeat("─", 70))
	var payload []byte
	var err error
	for _, p := range SlotPaths {
		if payload, err = ReadSlot(p); err == nil {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("recovery slot not found on the boot medium: %w", err)
	}
	if disks, err := Disks(ctx); err == nil {
		for _, d := range disks {
			if !d.IsMedium {
				c.say("Disk found: %s %d GB %s", d.Path, d.Size>>30, d.Model)
			}
		}
	}
	if payload == nil {
		c.say("This is the generic base ISO, with no recovery keys inside.")
		c.say("Create your own in the VaultForge app: Settings → Recovery ISO.")
		c.say("READY (generic)")
		select {}
	}

	var cfg *Config
	for tries := 1; tries <= 5; tries++ {
		fmt.Fprint(c.Out, "\nEnter your VaultForge master passphrase: ")
		pass, err := term.ReadPassword(int(c.In.Fd()))
		fmt.Fprintln(c.Out)
		if err != nil {
			// no terminal (automated test): read a line
			pass = []byte(c.ask(""))
		}
		if cfg, err = Unseal(payload, string(pass)); err == nil {
			break
		}
		c.say("Wrong passphrase (%d of 5).", tries)
		time.Sleep(time.Duration(tries) * 2 * time.Second)
	}
	if cfg == nil {
		c.say("Too many wrong passphrases. The keys stay locked until you reboot.")
		select {}
	}
	var names []string
	for n := range cfg.Servers {
		names = append(names, n)
	}
	c.say("✓ Keys unlocked (%s)", strings.Join(names, ", "))

	name := "recovery-" + randHex(2)
	var ip string
	for {
		c.ensureNetwork(ctx)
		c.ensureDNS(ctx, hostOf(cfg.NetBirdURL))
		c.say("Checking %s…", cfg.NetBirdURL)
		if err := checkReachable(ctx, cfg.NetBirdURL); err != nil {
			c.say("✗ Can't reach the NetBird server: %v", err)
		} else {
			c.say("Joining NetBird as %s (up to 90 seconds)…", name)
			if ip, err = joinNetBird(ctx, cfg, name); err == nil {
				break
			}
			c.say("✗ %v", err)
		}
		c.say("Ctrl+Alt+F2 opens a shell if you want to look around.")
		c.ask("Press Enter to try again… ")
	}
	c.say("✓ Joined NetBird as %s · %s", name, ip)

	srv, err := c.server(cfg, ip, name)
	if err != nil {
		return err
	}
	c.say("✓ Recovery agent listening on %s:7420", ip)
	c.say("")
	c.say("Waiting for the VaultForge app…")
	c.say("Open VaultForge on your PC → Disaster recovery. This console is %s.", name)
	return srv.ListenAndServeTLS("", "")
}

var nbIP = regexp.MustCompile(`(?m)^NetBird IP:\s*([0-9.]+)`)

func joinNetBird(ctx context.Context, cfg *Config, name string) (string, error) {
	_ = exec.CommandContext(ctx, "netbird", "service", "install").Run()
	_ = exec.CommandContext(ctx, "netbird", "service", "start").Run()
	time.Sleep(2 * time.Second)
	upCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	out, err := exec.CommandContext(upCtx, "netbird", "up", "--management-url", cfg.NetBirdURL, "--setup-key", cfg.SetupKey, "--hostname", name).CombinedOutput()
	if upCtx.Err() == context.DeadlineExceeded {
		return "", errors.New("netbird up timed out after 90 seconds (is the management URL right, and is UDP/443 open?)")
	}
	if err != nil {
		return "", fmt.Errorf("netbird up: %v: %s", err, strings.TrimSpace(string(out)))
	}
	for i := 0; i < 45; i++ {
		st, _ := exec.CommandContext(ctx, "netbird", "status").Output()
		if m := nbIP.FindSubmatch(st); m != nil {
			return string(m[1]), nil
		}
		time.Sleep(2 * time.Second)
	}
	return "", errors.New("NetBird did not assign an IP (check that the recovery setup key is still valid)")
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Status is GET /v1/status on a console.
type Status struct {
	Mode     string    `json:"mode"` // "recovery"
	Name     string    `json:"name"`
	Version  string    `json:"version"`
	Servers  []string  `json:"servers"`
	Targets  []string  `json:"targets"`
	Disks    []Disk    `json:"disks"`
	Firmware string    `json:"firmware"`
	Restore  *Progress `json:"restore,omitempty"`
}

func (c *Console) server(cfg *Config, ip, name string) (*http.Server, error) {
	cert, err := tls.X509KeyPair([]byte(cfg.Cert), []byte(cfg.Key))
	if err != nil {
		return nil, fmt.Errorf("console certificate: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(cfg.CACert)) {
		return nil, errors.New("bad CA in recovery config")
	}
	rest := &Restorer{Cfg: cfg, Restic: c.Restic, OnLog: func(s string) { c.say("%s", s) }}
	firmware := "bios"
	if _, err := os.Stat("/sys/firmware/efi"); err == nil {
		firmware = "uefi"
	}
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		st := Status{Mode: "recovery", Name: name, Version: c.Version, Firmware: firmware, Restore: rest.Progress()}
		for n := range cfg.Servers {
			st.Servers = append(st.Servers, n)
		}
		for _, t := range cfg.Targets {
			st.Targets = append(st.Targets, t.Name)
		}
		st.Disks, _ = Disks(r.Context())
		writeJSON(w, http.StatusOK, st)
	})
	mux.HandleFunc("GET /v1/recovery/images", func(w http.ResponseWriter, r *http.Request) {
		imgs, err := rest.Images(r.Context(), r.URL.Query().Get("server"), r.URL.Query().Get("source"))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, imgs)
	})
	mux.HandleFunc("POST /v1/recovery/restore", func(w http.ResponseWriter, r *http.Request) {
		var req Request
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := rest.Start(req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		c.say("Restore of %s onto %s started from the app.", req.Server, req.Disk)
		writeJSON(w, http.StatusAccepted, map[string]string{"started": req.Server})
	})
	mux.HandleFunc("POST /v1/recovery/poweroff", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "powering off"})
		go func() { time.Sleep(2 * time.Second); _ = exec.Command("systemctl", "poweroff").Run() }()
	})
	return &http.Server{
		Addr:              ip + ":7420",
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		TLSConfig: &tls.Config{
			MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert},
			ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert,
		},
	}, nil
}

// banner prints the VaultForge logo in teal, sized to the screen.
func (c *Console) banner() {
	lines := bannerNarrow
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w >= 90 {
		lines = bannerWide
	}
	fmt.Fprint(c.Out, "\x1b[2J\x1b[H\n")
	for _, l := range lines {
		fmt.Fprintf(c.Out, "  \x1b[1;36m%s\x1b[0m\n", l)
	}
	fmt.Fprintf(c.Out, "  \x1b[90m%s\x1b[0m\n\n", "BACKUP · RESTORE · RECOVER")
}
