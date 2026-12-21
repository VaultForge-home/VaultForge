package storage

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeBucket struct{ objs map[string][]byte }

func (f *fakeBucket) List(_ context.Context, prefix string) (map[string]int64, error) {
	out := map[string]int64{}
	for k, v := range f.objs {
		if len(k) >= len(prefix) && k[:len(prefix)] == prefix {
			out[k] = int64(len(v))
		}
	}
	return out, nil
}
func (f *fakeBucket) Put(_ context.Context, key string, r io.Reader, _ int64) error {
	b, err := io.ReadAll(r)
	f.objs[key] = b
	return err
}
func (f *fakeBucket) Delete(_ context.Context, key string) error { delete(f.objs, key); return nil }

func write(t *testing.T, dir, rel, body string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMirror(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "files/config", "cfg")
	write(t, dir, "files/data/aa/pack1", "packdata")
	write(t, dir, "images/disk.qcow2.partial", "in progress")

	b := &fakeBucket{objs: map[string][]byte{
		"mail-vps/files/config": []byte("cfg"),      // already there
		"mail-vps/old/pruned":   []byte("gone"),     // pruned locally
		"other-server/x":        []byte("not ours"), // outside prefix
	}}

	res, err := Mirror(context.Background(), dir, b, MirrorOptions{Prefix: "mail-vps"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Uploaded != 1 || res.Skipped != 1 || res.Deleted != 1 {
		t.Fatalf("result %+v", res)
	}
	if string(b.objs["mail-vps/files/data/aa/pack1"]) != "packdata" {
		t.Fatal("pack not uploaded")
	}
	if _, ok := b.objs["mail-vps/images/disk.qcow2.partial"]; ok {
		t.Fatal("partial file uploaded")
	}
	if _, ok := b.objs["other-server/x"]; !ok {
		t.Fatal("deleted an object outside the prefix")
	}
}

func TestMirrorNoDelete(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a", "1")
	b := &fakeBucket{objs: map[string][]byte{"p/old": []byte("x")}}
	res, err := Mirror(context.Background(), dir, b, MirrorOptions{Prefix: "p/", NoDelete: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Deleted != 0 || b.objs["p/old"] == nil {
		t.Fatal("NoDelete target lost a file")
	}
}

func (f *fakeBucket) Open(_ context.Context, key string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(string(f.objs[key]))), nil
}

func TestPullIsMirrorReversed(t *testing.T) {
	src := t.TempDir()
	write(t, src, "config", "cfg")
	write(t, src, "data/aa/pack1", "packdata")
	b := &fakeBucket{objs: map[string][]byte{}}
	if _, err := Mirror(context.Background(), src, b, MirrorOptions{Prefix: "game-vps/files"}); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	n, err := Pull(context.Background(), b, "game-vps/files", dst, nil)
	if err != nil || n != 2 {
		t.Fatalf("pulled %d, %v", n, err)
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "data", "aa", "pack1")); string(got) != "packdata" {
		t.Fatal("content differs")
	}
	if n, _ := Pull(context.Background(), b, "game-vps/files", dst, nil); n != 0 {
		t.Fatal("second pull should skip existing files")
	}
}
