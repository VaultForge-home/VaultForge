//go:build linux

package block

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRootSource(t *testing.T) {
	p := filepath.Join(t.TempDir(), "mountinfo")
	os.WriteFile(p, []byte(`22 1 0:21 / /proc rw - proc proc rw
26 1 8:4 / / rw,relatime shared:1 - ext4 /dev/sda4 rw
27 26 8:1 / /boot/efi rw - vfat /dev/sda1 rw
`), 0o600)
	src, err := rootSource(p)
	if err != nil || src != "/dev/sda4" {
		t.Fatalf("%q %v", src, err)
	}
}

func TestParentDisk(t *testing.T) {
	sys := t.TempDir()
	// /sys/block layout: devices/.../sda/sda4 (partition) and dm-0 -> slave sda3
	devs := filepath.Join(sys, "devices", "sda")
	os.MkdirAll(filepath.Join(devs, "sda4"), 0o755)
	os.WriteFile(filepath.Join(devs, "sda4", "partition"), []byte("4"), 0o644)
	os.MkdirAll(filepath.Join(devs, "sda3"), 0o755)
	os.WriteFile(filepath.Join(devs, "sda3", "partition"), []byte("3"), 0o644)
	cb := filepath.Join(sys, "class")
	os.MkdirAll(filepath.Join(cb, "dm-0", "slaves", "sda3"), 0o755)
	os.Symlink(devs, filepath.Join(cb, "sda"))
	os.Symlink(filepath.Join(devs, "sda4"), filepath.Join(cb, "sda4"))
	os.Symlink(filepath.Join(devs, "sda3"), filepath.Join(cb, "sda3"))

	for in, want := range map[string]string{"sda4": "sda", "dm-0": "sda", "sda": "sda"} {
		got, err := parentDisk(cb, in)
		if err != nil || got != want {
			t.Errorf("parentDisk(%s) = %q, %v; want %s", in, got, err, want)
		}
	}
}
