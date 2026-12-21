package storage

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Getter is what Pull needs from a bucket.
type Getter interface {
	List(ctx context.Context, prefix string) (map[string]int64, error)
	Open(ctx context.Context, key string) (io.ReadCloser, error)
}

// Pull is the reverse of Mirror: it downloads everything under prefix into
// localDir, skipping files that are already there with the same size.
// Used to bring a repository back to a rebuilt server, or to a server whose
// local copy was lost, before new backups are added to it.
func Pull(ctx context.Context, b Getter, prefix, localDir string, onProgress func(done, total int64)) (int, error) {
	prefix = strings.TrimSuffix(prefix, "/") + "/"
	remote, err := b.List(ctx, prefix)
	if err != nil {
		return 0, err
	}
	var total, done int64
	for _, size := range remote {
		total += size
	}
	n := 0
	for key, size := range remote {
		rel := strings.TrimPrefix(key, prefix)
		if rel == "" || strings.Contains(rel, "..") {
			continue
		}
		dst := filepath.Join(localDir, filepath.FromSlash(rel))
		if st, err := os.Stat(dst); err == nil && st.Size() == size {
			done += size
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return n, err
		}
		if err := download(ctx, b, key, dst); err != nil {
			return n, fmt.Errorf("download %s: %w", key, err)
		}
		n++
		done += size
		if onProgress != nil {
			onProgress(done, total)
		}
	}
	return n, nil
}

func download(ctx context.Context, b Getter, key, dst string) error {
	r, err := b.Open(ctx, key)
	if err != nil {
		return err
	}
	defer r.Close()
	tmp := dst + ".partial"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}
