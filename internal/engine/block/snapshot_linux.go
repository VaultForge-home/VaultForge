//go:build linux

package block

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// LVMSnapshot creates a copy-on-write snapshot of an LVM logical volume so a
// running server can be imaged consistently. Call the returned release func
// when the image is done.
func LVMSnapshot(ctx context.Context, lv, size string) (device string, release func() error, err error) {
	parts := strings.Split(strings.TrimPrefix(lv, "/dev/"), "/")
	if len(parts) != 2 {
		return "", nil, fmt.Errorf("expected /dev/<vg>/<lv>, got %q", lv)
	}
	name := parts[1] + "-vfsnap"
	if out, err := exec.CommandContext(ctx, "lvcreate", "-s", "-n", name, "-L", size, lv).CombinedOutput(); err != nil {
		return "", nil, fmt.Errorf("lvcreate: %v: %s", err, out)
	}
	device = "/dev/" + parts[0] + "/" + name
	release = func() error {
		out, err := exec.Command("lvremove", "-f", device).CombinedOutput()
		if err != nil {
			return fmt.Errorf("lvremove: %v: %s", err, out)
		}
		return nil
	}
	return device, release, nil
}

// Freeze pauses writes to a mounted filesystem (fsfreeze) for a short,
// consistent copy when LVM is not available. Keep the frozen window short.
func Freeze(ctx context.Context, mountpoint string) (thaw func() error, err error) {
	if out, err := exec.CommandContext(ctx, "fsfreeze", "--freeze", mountpoint).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("fsfreeze: %v: %s", err, out)
	}
	return func() error {
		return exec.Command("fsfreeze", "--unfreeze", mountpoint).Run()
	}, nil
}
