package block

import (
	"bytes"
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
)

func makeDisk(t *testing.T) (string, []byte) {
	t.Helper()
	// 3 chunks of data, 2 zero chunks, then a partial tail chunk.
	data := make([]byte, 5*ChunkSize+12345)
	rand.Read(data[:ChunkSize])
	rand.Read(data[3*ChunkSize : 4*ChunkSize])
	rand.Read(data[5*ChunkSize:])
	p := filepath.Join(t.TempDir(), "disk.img")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p, data
}

func TestImageRoundTrip(t *testing.T) {
	for _, mode := range []Mode{SkipZero, EverySector} {
		t.Run(string(mode), func(t *testing.T) {
			disk, want := makeDisk(t)
			dst := filepath.Join(t.TempDir(), "out.raw")
			res, err := Image(context.Background(), disk, dst, Options{Mode: mode})
			if err != nil {
				t.Fatal(err)
			}
			got, _ := os.ReadFile(dst)
			if !bytes.Equal(got, want) {
				t.Fatal("image differs from source disk")
			}
			if res.Size != int64(len(want)) {
				t.Fatalf("size %d, want %d", res.Size, len(want))
			}
			wantWritten := int64(len(want))
			if mode == SkipZero {
				wantWritten = 2*ChunkSize + 12345
			}
			if res.BytesWritten != wantWritten {
				t.Fatalf("wrote %d bytes, want %d", res.BytesWritten, wantWritten)
			}
		})
	}
}

func TestImageCancelled(t *testing.T) {
	disk, _ := makeDisk(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dst := filepath.Join(t.TempDir(), "out.raw")
	if _, err := Image(ctx, disk, dst, Options{}); err == nil {
		t.Fatal("expected cancellation error")
	}
	if _, err := os.Stat(dst + ".partial"); !os.IsNotExist(err) {
		t.Fatal("partial file left behind")
	}
}

func TestStreamAndExpand(t *testing.T) {
	disk, want := makeDisk(t)
	var buf bytes.Buffer
	res, err := Stream(context.Background(), disk, &buf, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Size != int64(len(want)) {
		t.Fatalf("size %d", res.Size)
	}
	if buf.Len() >= len(want) {
		t.Fatalf("not compressed: %d >= %d", buf.Len(), len(want))
	}
	out := filepath.Join(t.TempDir(), "restored.raw")
	n, err := Expand(context.Background(), &buf, out)
	if err != nil || n != int64(len(want)) {
		t.Fatalf("expand: %d %v", n, err)
	}
	got, _ := os.ReadFile(out)
	if !bytes.Equal(got, want) {
		t.Fatal("expanded image differs from the disk")
	}
}
