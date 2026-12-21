package recovery

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Disk is a whole disk the console could restore onto.
type Disk struct {
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	Model    string `json:"model"`
	Empty    bool   `json:"empty"`     // no partitions
	IsMedium bool   `json:"is_medium"` // the USB stick or CD we booted from
}

type lsblkDev struct {
	Name       string     `json:"name"`
	Path       string     `json:"path"`
	Type       string     `json:"type"`
	Size       int64      `json:"size"`
	Model      string     `json:"model"`
	FSType     string     `json:"fstype"`
	MountPoint string     `json:"mountpoint"`
	Children   []lsblkDev `json:"children"`
}

func lsblk(ctx context.Context, args ...string) ([]lsblkDev, error) {
	out, err := exec.CommandContext(ctx, "lsblk", append([]string{"-J", "-b", "-o", "NAME,PATH,TYPE,SIZE,MODEL,FSTYPE,MOUNTPOINT"}, args...)...).Output()
	if err != nil {
		return nil, fmt.Errorf("lsblk: %w", err)
	}
	return parseLsblk(out)
}

func parseLsblk(out []byte) ([]lsblkDev, error) {
	var v struct {
		Devices []lsblkDev `json:"blockdevices"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return nil, err
	}
	return v.Devices, nil
}

// mediumDevice is the device holding the live system (/run/live/medium).
func mediumDevice() string {
	b, _ := os.ReadFile("/proc/mounts")
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) > 1 && f[1] == "/run/live/medium" {
			return f[0]
		}
	}
	return ""
}

// Disks lists whole disks, marking the boot medium so it is never offered.
func Disks(ctx context.Context) ([]Disk, error) {
	devs, err := lsblk(ctx, "-d")
	if err != nil {
		return nil, err
	}
	full, _ := lsblk(ctx)
	return disksFrom(devs, full, mediumDevice()), nil
}

func disksFrom(devs, full []lsblkDev, medium string) []Disk {
	var out []Disk
	for _, d := range devs {
		if d.Type != "disk" {
			continue
		}
		disk := Disk{Path: d.Path, Size: d.Size, Model: strings.TrimSpace(d.Model), Empty: true}
		for _, f := range full {
			if f.Path != d.Path {
				continue
			}
			disk.Empty = len(f.Children) == 0
			for _, c := range f.Children {
				if c.Path == medium {
					disk.IsMedium = true
				}
			}
		}
		if d.Path == medium {
			disk.IsMedium = true
		}
		out = append(out, disk)
	}
	return out
}

// rootCandidate is a filesystem that may hold the restored system.
type rootCandidate struct {
	Dev       string // /dev/sda4 or /dev/mapper/vg-root
	FSType    string
	Partition string // the partition to grow (the PV for LVM)
	LVM       bool
}

// candidates lists filesystems on disk, largest first, LVM volumes included.
func candidates(devs []lsblkDev, disk string) []rootCandidate {
	var out []rootCandidate
	var walk func(d lsblkDev, part string, lvm bool)
	walk = func(d lsblkDev, part string, lvm bool) {
		if d.Type == "part" {
			part = d.Path
		}
		if d.Type == "lvm" {
			lvm = true
		}
		switch d.FSType {
		case "ext4", "ext3", "xfs", "btrfs":
			out = append(out, rootCandidate{Dev: d.Path, FSType: d.FSType, Partition: part, LVM: lvm})
		}
		for _, c := range d.Children {
			walk(c, part, lvm)
		}
	}
	for _, d := range devs {
		if d.Path == disk {
			walk(d, "", false)
		}
	}
	return out
}

// partNumber returns 4 for /dev/sda4 and 1 for /dev/nvme0n1p1.
func partNumber(part string) (string, error) {
	base := filepath.Base(part)
	i := len(base)
	for i > 0 && base[i-1] >= '0' && base[i-1] <= '9' {
		i--
	}
	if i == len(base) {
		return "", fmt.Errorf("%s is not a partition", part)
	}
	return base[i:], nil
}
