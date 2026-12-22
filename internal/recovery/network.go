package recovery

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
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
