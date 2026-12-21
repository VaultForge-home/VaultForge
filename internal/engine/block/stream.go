package block

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/klauspost/compress/zstd"
)

// Stream reads a whole device and writes it zstd-compressed to w, without
// any local copy. Empty (zero) regions compress to almost nothing. The image
// is crash-consistent: like pulling the plug and copying the disk. Restores
// lay the newest file backup on top for consistent files.
func Stream(ctx context.Context, device string, w io.Writer, opt Options) (*Result, error) {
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
	zw, err := zstd.NewWriter(w, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(2))
	if err != nil {
		return nil, err
	}
	p := Progress{Total: size, Started: time.Now()}
	buf := make([]byte, ChunkSize)
	last := time.Time{}
	for p.BytesRead < size {
		if err := ctx.Err(); err != nil {
			zw.Close()
			return nil, err
		}
		want := int64(ChunkSize)
		if size-p.BytesRead < want {
			want = size - p.BytesRead
		}
		n, err := io.ReadFull(src, buf[:want])
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
			zw.Close()
			return nil, fmt.Errorf("read at offset %d: %w", p.BytesRead, err)
		}
		if _, err := zw.Write(buf[:n]); err != nil {
			zw.Close()
			return nil, err
		}
		p.BytesRead += int64(n)
		if !bytes.Equal(buf[:n], zeroChunk[:n]) {
			p.BytesWritten += int64(n)
		}
		if opt.OnProgress != nil && time.Since(last) > time.Second {
			opt.OnProgress(p)
			last = time.Now()
		}
		if n == 0 {
			break
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	if opt.OnProgress != nil {
		opt.OnProgress(p)
	}
	return &Result{Size: size, BytesWritten: p.BytesWritten, Duration: time.Since(p.Started)}, nil
}

// Expand decompresses a streamed image into a sparse raw file, so a 156 GB
// disk with 38 GB used takes about 38 GB on disk.
func Expand(ctx context.Context, r io.Reader, dst string) (int64, error) {
	zr, err := zstd.NewReader(r)
	if err != nil {
		return 0, err
	}
	defer zr.Close()
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	buf := make([]byte, ChunkSize)
	var off int64
	for {
		if err := ctx.Err(); err != nil {
			return off, err
		}
		n, err := io.ReadFull(zr, buf)
		if n > 0 {
			if !bytes.Equal(buf[:n], zeroChunk[:n]) {
				if _, werr := f.WriteAt(buf[:n], off); werr != nil {
					return off, werr
				}
			}
			off += int64(n)
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			break
		}
		if err != nil {
			return off, err
		}
	}
	return off, f.Truncate(off)
}
