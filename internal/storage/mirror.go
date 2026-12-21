// Package storage replicates the local repository to S3-compatible targets.
//
// Every backup is written to the local repository first. Mirror then copies
// any file the target does not have yet. Repository files are immutable and
// content-addressed (restic packs, image files), so "same key + same size"
// means "already uploaded", and a broken upload is simply retried next run.
package storage

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Bucket is the small slice of S3 that mirroring needs. The real
// implementation is S3Bucket; tests use an in-memory fake.
type Bucket interface {
	List(ctx context.Context, prefix string) (map[string]int64, error)
	Put(ctx context.Context, key string, r io.Reader, size int64) error
	Delete(ctx context.Context, key string) error
}

// MirrorOptions controls one mirror run.
type MirrorOptions struct {
	Prefix   string // key prefix in the bucket, e.g. "mail-vps/"
	NoDelete bool   // keep remote files that were pruned locally (bucket lock)
	// BytesPerSecond limits upload speed; 0 = unlimited.
	BytesPerSecond int64
	OnFile         func(key string, size int64)
	// OnProgress reports bytes uploaded so far out of the bytes to upload.
	OnProgress func(done, total int64)
}

// MirrorResult summarises a run.
type MirrorResult struct {
	Uploaded      int
	UploadedBytes int64
	Deleted       int
	Skipped       int
}

// Mirror makes the bucket contain everything under localDir.
func Mirror(ctx context.Context, localDir string, b Bucket, opt MirrorOptions) (*MirrorResult, error) {
	prefix := strings.TrimSuffix(opt.Prefix, "/")
	if prefix != "" {
		prefix += "/"
	}
	remote, err := b.List(ctx, prefix)
	if err != nil {
		return nil, fmt.Errorf("list remote: %w", err)
	}

	local := map[string]int64{}
	var keys []string
	err = filepath.WalkDir(localDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if strings.HasSuffix(p, ".partial") || strings.HasSuffix(p, ".lock") {
			return nil // never upload files that are still being written
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(localDir, p)
		key := prefix + path.Clean(filepath.ToSlash(rel))
		local[key] = info.Size()
		keys = append(keys, key)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(keys)

	res := &MirrorResult{}
	var todo []string
	var total, done int64
	for _, key := range keys {
		if rs, ok := remote[key]; ok && rs == local[key] {
			res.Skipped++
			continue
		}
		todo = append(todo, key)
		total += local[key]
	}
	report := func() {
		if opt.OnProgress != nil {
			opt.OnProgress(done, total)
		}
	}
	report()
	for _, key := range todo {
		size := local[key]
		if err := ctx.Err(); err != nil {
			return res, err
		}
		f, err := os.Open(filepath.Join(localDir, filepath.FromSlash(strings.TrimPrefix(key, prefix))))
		if err != nil {
			return res, err
		}
		var r io.Reader = f
		if opt.BytesPerSecond > 0 {
			r = &throttled{r: f, bps: opt.BytesPerSecond, start: time.Now()}
		}
		err = b.Put(ctx, key, r, size)
		f.Close()
		if err != nil {
			return res, fmt.Errorf("upload %s: %w", key, err)
		}
		res.Uploaded++
		res.UploadedBytes += size
		done += size
		report()
		if opt.OnFile != nil {
			opt.OnFile(key, size)
		}
	}

	if !opt.NoDelete {
		for key := range remote {
			if _, ok := local[key]; ok {
				continue
			}
			if err := b.Delete(ctx, key); err != nil {
				return res, fmt.Errorf("delete %s: %w", key, err)
			}
			res.Deleted++
		}
	}
	return res, nil
}

// throttled is a simple average-rate limiter for uploads.
type throttled struct {
	r     io.Reader
	bps   int64
	n     int64
	start time.Time
}

func (t *throttled) Read(p []byte) (int, error) {
	if max := int(t.bps / 4); len(p) > max && max > 0 {
		p = p[:max]
	}
	n, err := t.r.Read(p)
	t.n += int64(n)
	if ahead := time.Duration(float64(t.n)/float64(t.bps)*float64(time.Second)) - time.Since(t.start); ahead > 0 {
		time.Sleep(ahead)
	}
	return n, err
}
