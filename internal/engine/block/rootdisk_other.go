//go:build !linux

package block

import "errors"

// RootDisk is only implemented on Linux for now.
func RootDisk() (string, int64, error) {
	return "", 0, errors.New("disk images of the system disk are only supported on Linux servers for now")
}
