package recovery

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

// ask prints a prompt and reads one line from the keyboard.
func (c *Console) ask(prompt string) string {
	if c.reader == nil {
		c.reader = bufio.NewReader(c.In)
	}
	fmt.Fprint(c.Out, prompt)
	line, _ := c.reader.ReadString('\n')
	return strings.TrimSpace(line)
}

// nic is the first wired network interface.
func nic() string {
	ents, _ := os.ReadDir("/sys/class/net")
	for _, e := range ents {
		n := e.Name()
		if strings.HasPrefix(n, "en") || strings.HasPrefix(n, "eth") {
			return n
		}
	}
	return ""
}

func hasDefaultRoute(ctx context.Context) bool {
	out, _ := exec.CommandContext(ctx, "ip", "-4", "route", "show", "default").Output()
	return strings.Contains(string(out), "default")
}

func ipv4Of(ifname string) string {
	i, err := net.InterfaceByName(ifname)
	if err != nil {
		return ""
	}
	addrs, _ := i.Addrs()
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
			return ipn.String()
		}
	}
	return ""
}

// ensureNetwork waits for DHCP and, if there is none, asks for a static IP.
func (c *Console) ensureNetwork(ctx context.Context) {
	ifname := nic()
	c.say("Waiting for a network address (DHCP) on %s…", ifname)
	for i := 0; i < 20; i++ {
		if hasDefaultRoute(ctx) {
			c.say("✓ Network up: %s %s", ifname, ipv4Of(ifname))
			return
		}
		time.Sleep(2 * time.Second)
	}
	for {
		c.say("No address from DHCP. Many VPS hosts need the server's static IP set by hand.")
		c.say("Use the same IP, gateway and DNS your VPS provider gave the server.")
		addr := c.ask("IP address with prefix (e.g. 203.0.113.10/24), or Enter to wait for DHCP again: ")
		if addr == "" {
			for i := 0; i < 15; i++ {
				if hasDefaultRoute(ctx) {
					c.say("✓ Network up: %s %s", ifname, ipv4Of(ifname))
					return
				}
				time.Sleep(2 * time.Second)
			}
			continue
		}
		if !strings.Contains(addr, "/") {
			addr += "/24"
		}
		gw := c.ask("Gateway: ")
		dns := c.ask("DNS server (Enter for 1.1.1.1): ")
		if dns == "" {
			dns = "1.1.1.1"
		}
		if err := setStatic(ctx, ifname, addr, gw, dns); err != nil {
			c.say("✗ %v", err)
			continue
		}
		if hasDefaultRoute(ctx) {
			c.say("✓ Network set: %s %s via %s", ifname, addr, gw)
			return
		}
	}
}

func setStatic(ctx context.Context, ifname, addr, gw, dns string) error {
	if _, _, err := net.ParseCIDR(addr); err != nil {
		return fmt.Errorf("%q is not an IP address with a prefix", addr)
	}
	if net.ParseIP(gw) == nil {
		return fmt.Errorf("%q is not a gateway IP", gw)
	}
	// Stop networkd from undoing the manual address.
	_ = exec.CommandContext(ctx, "networkctl", "down", ifname).Run()
	_ = exec.CommandContext(ctx, "systemctl", "stop", "systemd-networkd").Run()
	cmds := [][]string{
		{"ip", "link", "set", ifname, "up"},
		{"ip", "addr", "flush", "dev", ifname},
		{"ip", "addr", "add", addr, "dev", ifname},
		{"ip", "route", "replace", "default", "via", gw, "dev", ifname},
	}
	for _, a := range cmds {
		if out, err := exec.CommandContext(ctx, a[0], a[1:]...).CombinedOutput(); err != nil {
			return fmt.Errorf("%s: %v %s", strings.Join(a, " "), err, strings.TrimSpace(string(out)))
		}
	}
	if exec.CommandContext(ctx, "resolvectl", "dns", ifname, dns).Run() != nil {
		os.Remove("/etc/resolv.conf")
		os.WriteFile("/etc/resolv.conf", []byte("nameserver "+dns+"\n"), 0o644)
	}
	return nil
}

// ensureDNS makes sure names resolve. The live system can boot with an
// empty /etc/resolv.conf, so point it at systemd-resolved (which has the DNS
// servers from DHCP) and fall back to public resolvers.
func (c *Console) ensureDNS(ctx context.Context, host string) {
	if resolves(ctx, host) {
		return
	}
	c.say("Names don't resolve yet; fixing DNS…")
	if _, err := os.Stat("/run/systemd/resolve/stub-resolv.conf"); err == nil {
		os.Remove("/etc/resolv.conf")
		os.Symlink("/run/systemd/resolve/stub-resolv.conf", "/etc/resolv.conf")
		if resolves(ctx, host) {
			c.say("✓ DNS working (systemd-resolved)")
			return
		}
	}
	os.Remove("/etc/resolv.conf")
	os.WriteFile("/etc/resolv.conf", []byte("nameserver 1.1.1.1\nnameserver 8.8.8.8\n"), 0o644)
	if resolves(ctx, host) {
		c.say("✓ DNS working (1.1.1.1, 8.8.8.8)")
		return
	}
	c.say("✗ Still can't resolve %s. Check that the network allows DNS.", host)
}

func resolves(ctx context.Context, host string) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Pure-Go resolver re-reads /etc/resolv.conf, so a fix takes effect at once.
	r := &net.Resolver{PreferGo: true}
	addrs, err := r.LookupHost(ctx, host)
	return err == nil && len(addrs) > 0
}

// hostOf returns the host name in a URL like https://vpn.example.com:443.
func hostOf(u string) string {
	if p, err := url.Parse(u); err == nil && p.Hostname() != "" {
		return p.Hostname()
	}
	return u
}

// checkReachable tells whether the NetBird management server answers.
func checkReachable(ctx context.Context, url string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	cl := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{}}}
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}
