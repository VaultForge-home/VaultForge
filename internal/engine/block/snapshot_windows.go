//go:build windows

package block

import (
	"context"
	"errors"
)

// VSSSnapshot will create a Volume Shadow Copy so a running Windows machine
// can be imaged consistently.
//
// TODO(roadmap M5): implement through the VSS COM API (IVssBackupComponents),
// e.g. with github.com/mxk/go-vss, then image the shadow-copy device path.
func VSSSnapshot(ctx context.Context, volume string) (device string, release func() error, err error) {
	return "", nil, errors.New("VSS block snapshots are not implemented yet")
}
