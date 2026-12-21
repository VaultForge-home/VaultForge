package provision

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// SSHTarget is how to reach a server for a one-time install.
type SSHTarget struct {
	Host     string // ip or name, optional :port
	User     string
	Password string
	KeyPEM   string // private key; used instead of the password when set
	// Fingerprint the user confirmed ("SHA256:..."). Required to run.
	Fingerprint string
}

func (t SSHTarget) addr() string {
	if _, _, err := net.SplitHostPort(t.Host); err == nil {
		return t.Host
	}
	return net.JoinHostPort(t.Host, "22")
}

func (t SSHTarget) auth() ([]ssh.AuthMethod, error) {
	if t.KeyPEM != "" {
		signer, err := ssh.ParsePrivateKey([]byte(t.KeyPEM))
		if err != nil {
			return nil, fmt.Errorf("SSH key: %w", err)
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	}
	pw := t.Password
	return []ssh.AuthMethod{
		ssh.Password(pw),
		ssh.KeyboardInteractive(func(_, _ string, qs []string, _ []bool) ([]string, error) {
			ans := make([]string, len(qs))
			for i := range ans {
				ans[i] = pw
			}
			return ans, nil
		}),
	}, nil
}

var errGotKey = errors.New("got host key")

// Fingerprint connects just far enough to read the server's host key, so
// the user can confirm it before any password is sent.
func Fingerprint(ctx context.Context, host string) (string, error) {
	var fp string
	cfg := &ssh.ClientConfig{
		User: "fingerprint",
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			fp = ssh.FingerprintSHA256(key)
			return errGotKey
		},
		Timeout: 15 * time.Second,
	}
	d := net.Dialer{Timeout: 15 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", SSHTarget{Host: host}.addr())
	if err != nil {
		return "", err
	}
	defer conn.Close()
	_, _, _, err = ssh.NewClientConn(conn, host, cfg)
	if fp != "" {
		return fp, nil
	}
	return "", fmt.Errorf("could not read host key: %v", err)
}

// RunScript runs a script as root over SSH and calls onLine for each output
// line. The host key must match the confirmed fingerprint.
func RunScript(ctx context.Context, t SSHTarget, script string, onLine func(string)) error {
	if t.Fingerprint == "" {
		return errors.New("confirm the server fingerprint first")
	}
	auth, err := t.auth()
	if err != nil {
		return err
	}
	cfg := &ssh.ClientConfig{
		User: t.User,
		Auth: auth,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if got := ssh.FingerprintSHA256(key); got != t.Fingerprint {
				return fmt.Errorf("host key changed: expected %s, got %s", t.Fingerprint, got)
			}
			return nil
		},
		Timeout: 20 * time.Second,
	}
	d := net.Dialer{Timeout: 20 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", t.addr())
	if err != nil {
		return err
	}
	c, chans, reqs, err := ssh.NewClientConn(conn, t.addr(), cfg)
	if err != nil {
		conn.Close()
		return fmt.Errorf("SSH login failed: %w", err)
	}
	client := ssh.NewClient(c, chans, reqs)
	defer client.Close()
	go func() { <-ctx.Done(); client.Close() }()

	sess, err := client.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	cmd := "bash -s"
	if t.User != "root" {
		// sudo reads the password from the first line of stdin
		cmd = "sudo -S -p '' bash -s"
		script = t.Password + "\n" + script
	}
	sess.Stdin = strings.NewReader(script)
	out, err := sess.StdoutPipe()
	if err != nil {
		return err
	}
	sess.Stderr = nil
	if err := sess.Start(cmd); err != nil {
		return err
	}
	sc := bufio.NewScanner(out)
	var lastErr string
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "VF-ERROR ") {
			lastErr = strings.TrimPrefix(line, "VF-ERROR ")
		}
		if onLine != nil {
			onLine(line)
		}
	}
	if err := sess.Wait(); err != nil {
		if lastErr != "" {
			return errors.New(lastErr)
		}
		return fmt.Errorf("install script failed: %w", err)
	}
	return nil
}
