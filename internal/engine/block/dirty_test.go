package block

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestExpandToDirtyZeroesOldData(t *testing.T) {
	ctx := context.Background()
	img := make([]byte, 3*ChunkSize)
	copy(img, []byte("hello")) // chunk 0 has data, chunks 1-2 are zero
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	os.WriteFile(src, img, 0o600)
	var z bytes.Buffer
	if _, err := Stream(ctx, src, &z, Options{}); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "disk")
	old := bytes.Repeat([]byte{0xAB}, len(img))
	os.WriteFile(p, old, 0o600)
	f, _ := os.OpenFile(p, os.O_RDWR, 0)
	defer f.Close()
	if _, err := ExpandToDirty(ctx, bytes.NewReader(z.Bytes()), f, nil); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p)
	if !bytes.Equal(got, img) {
		t.Fatal("old data left in zero areas")
	}
}
