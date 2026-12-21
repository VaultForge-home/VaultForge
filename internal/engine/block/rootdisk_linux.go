//go:build linux

package block

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// RootDisk finds the whole disk that holds the root filesystem, e.g.
// /dev/sda for a root on /dev/sda4, or the disk under an LVM volume.
func RootDisk() (device string, size int64, err error) {
	src, err := rootSource("/proc/self/mountinfo")
	if err != nil {
		return "", 0, err
	}
	real, err := filepath.EvalSymlinks(src)
	if err != nil {
		real = src
	}
	disk, err := parentDisk("/sys/class/block", filepath.Base(real))
	if err != nil {
		return "", 0, err
	}
	b, err := os.ReadFile(filepath.Join("/sys/class/block", disk, "size"))
	if err != nil {
		return "", 0, err
	}
	sectors, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return "/dev/" + disk, sectors * 512, nil
}

// rootSource returns the device mounted at / from a mountinfo file.
func rootSource(mountinfo string) (string, error) {
	f, err := os.Open(mountinfo)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		// id parent major:minor root mountpoint options ... - fstype source superopts
		fields := strings.Fields(sc.Text())
		if len(fields) < 10 || fields[4] != "/" {
			continue
		}
		for i, f := range fields {
			if f == "-" && i+2 < len(fields) {
				return fields[i+2], nil
			}
		}
	}
	return "", errors.New("root filesystem not found in mountinfo")
}

// parentDisk walks from a partition or device-mapper volume to its disk.
func parentDisk(sysBlock, name string) (string, error) {
	for depth := 0; depth < 8; depth++ {
		dir := filepath.Join(sysBlock, name)
		// device-mapper (LVM, LUKS): follow the first slave
		if slaves, _ := os.ReadDir(filepath.Join(dir, "slaves")); len(slaves) > 0 {
			name = slaves[0].Name()
			continue
		}
		// a partition has a "partition" file; its parent directory is the disk
		if _, err := os.Stat(filepath.Join(dir, "partition")); err == nil {
			real, err := filepath.EvalSymlinks(dir)
			if err != nil {
				return "", err
			}
			return filepath.Base(filepath.Dir(real)), nil
		}
		return name, nil
	}
	return "", fmt.Errorf("could not find the disk under %s", name)
}
