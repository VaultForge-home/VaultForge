// Package block takes block-level (whole disk) images.
//
// An image copies the disk underneath the filesystem: partition table,
// bootloader and every partition, whatever filesystem they use. That makes
// it the most exact clone and the one that boots as a VM after conversion.
package block

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// Mode decides which blocks are copied.
type Mode string

const (
	// EverySector copies every sector, zeros included (true sector-by-sector clone).
	EverySector Mode = "every-sector"
	// SkipZero leaves all-zero blocks as holes in a sparse file. The result is
	// byte-identical when read back, but much smaller on disk and to upload.
	SkipZero Mode = "skip-zero"
)

// ChunkSize is the read size. 4 MiB balances syscall count and memory.
const ChunkSize = 4 << 20

// Progress is reported while an image is taken.
type Progress struct {
	BytesRead    int64
	BytesWritten int64 // non-zero data actually written
	Total        int64
	Started      time.Time
}

// Options for one image run.
type Options struct {
	Mode       Mode
	OnProgress func(Progress)
	// Size overrides the detected device size (needed for some Windows devices).
	Size int64
}

// Result describes a finished image.
type Result struct {
	Path         string
	Size         int64 // logical disk size
	BytesWritten int64 // data blocks stored
	Duration     time.Duration
}

// Image copies device to a raw image file at dst.
// The source must not change during the copy: image a snapshot (LVM, VSS)
// or a disk that is not mounted (rescue mode).
func Image(ctx context.Context, device, dst string, opt Options) (*Result, error) {
	src, err := os.Open(device)
	if err != nil {
		return nil, fmt.Errorf("open %s (are you root/Administrator?): %w", device, err)
	}
	defer src.Close()

	size := opt.Size
	if size == 0 {
		if size, err = src.Seek(0, io.SeekEnd); err != nil {
			return nil, fmt.Errorf("detect size of %s: %w", device, err)
		}
		if _, err = src.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
	}

	out, err := os.OpenFile(dst+".partial", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	res, err := copyBlocks(ctx, src, out, size, opt)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst + ".partial")
		return nil, err
	}
	if err := os.Rename(dst+".partial", dst); err != nil {
		return nil, err
	}
	res.Path = dst
	return res, nil
}

var zeroChunk = make([]byte, ChunkSize)

// copyBlocks is the core loop, separated so it can be tested on plain files.
func copyBlocks(ctx context.Context, src io.Reader, dst *os.File, size int64, opt Options) (*Result, error) {
	if opt.Mode == "" {
		opt.Mode = SkipZero
	}
	p := Progress{Total: size, Started: time.Now()}
	buf := make([]byte, ChunkSize)
	var off int64
	lastReport := time.Time{}
	for off < size {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		want := int64(ChunkSize)
		if size-off < want {
			want = size - off
		}
		n, err := io.ReadFull(src, buf[:want])
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, fmt.Errorf("read at offset %d: %w", off, err)
		}
		chunk := buf[:n]
		if opt.Mode == SkipZero && bytes.Equal(chunk, zeroChunk[:n]) {
			// leave a hole; the file is extended by Truncate at the end
		} else {
			if _, err := dst.WriteAt(chunk, off); err != nil {
				return nil, err
			}
			p.BytesWritten += int64(n)
		}
		off += int64(n)
		p.BytesRead = off
		if opt.OnProgress != nil && time.Since(lastReport) > time.Second {
			opt.OnProgress(p)
			lastReport = time.Now()
		}
		if n == 0 {
			break
		}
	}
	if err := dst.Truncate(size); err != nil {
		return nil, err
	}
	if opt.OnProgress != nil {
		opt.OnProgress(p)
	}
	return &Result{Size: size, BytesWritten: p.BytesWritten, Duration: time.Since(p.Started)}, nil
}
