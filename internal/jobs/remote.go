package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/VaultForge-home/vaultforge/internal/config"
	"github.com/VaultForge-home/vaultforge/internal/engine/block"
	"github.com/VaultForge-home/vaultforge/internal/storage"
)

// remotePrefix is "<target prefix>/<server>/<sub>" inside a bucket, the same
// layout Mirror produces from the local repository.
func remotePrefix(t config.S3Target, server, sub string) string {
	return strings.Trim(path.Join(t.Prefix, server, sub), "/")
}

// seedFromTargets protects the S3 copies when the local repository is
// missing (a rebuilt server, or a lost disk): instead of starting a new,
// different repository that would then be mixed into the old one in the
// bucket, it first downloads the existing repository from a target.
func (r *Runner) seedFromTargets(ctx context.Context, progressID string) error {
	local := filepath.Join(r.ServerDir(), "files")
	if _, err := os.Stat(filepath.Join(local, "config")); err == nil {
		return nil
	}
	for _, t := range r.Cfg.Targets {
		b, err := storage.NewS3(t)
		if err != nil {
			continue
		}
		prefix := remotePrefix(t, r.Cfg.ServerName, "files")
		objs, err := b.List(ctx, prefix+"/config")
		if err != nil || len(objs) == 0 {
			continue
		}
		r.Log.Info("local repository missing; downloading it from target", "target", t.Name)
		_, err = storage.Pull(ctx, b, prefix, local, func(done, total int64) {
			r.setProgress(progressID, "Downloading backups from "+t.Name, done, total)
		})
		if err != nil {
			return fmt.Errorf("download existing backups from %s: %w", t.Name, err)
		}
		return nil
	}
	return nil
}

// runImageStream images a disk straight into the first target.
func (r *Runner) runImageStream(ctx context.Context, j *config.Job, run *Run) error {
	t := r.target(j.Targets[0])
	b, err := storage.NewS3(*t)
	if err != nil {
		return err
	}
	stamp := time.Now().UTC().Format("20060102-150405")
	name := fmt.Sprintf("%s-%s-%s.img.zst", r.Cfg.ServerName, j.ID, stamp)
	key := remotePrefix(*t, r.Cfg.ServerName, "images") + "/" + name

	pr, pw := io.Pipe()
	up := make(chan error, 1)
	var uploaded int64
	go func() {
		n, err := b.PutStream(ctx, key, pr)
		uploaded = n
		pr.CloseWithError(err)
		up <- err
	}()
	res, err := block.Stream(ctx, j.Device, pw, block.Options{OnProgress: func(p block.Progress) {
		r.setProgress(j.ID, "Imaging "+j.Device+" to "+t.Name, p.BytesRead, p.Total)
	}})
	pw.CloseWithError(err)
	if uerr := <-up; err == nil {
		err = uerr
	}
	if err != nil {
		return err
	}
	// Sidecar with what a restore needs to know before writing a disk.
	firmware := "bios"
	if _, err := os.Stat("/sys/firmware/efi"); err == nil {
		firmware = "uefi"
	}
	meta, _ := json.Marshal(ImageMeta{Server: r.Cfg.ServerName, Device: j.Device, DiskSize: res.Size, Firmware: firmware, Created: time.Now().UTC()})
	_ = b.PutOverwrite(ctx, key+".json", bytes.NewReader(meta), int64(len(meta)))
	run.Bytes = uploaded
	run.Message = fmt.Sprintf("disk image %s (%s disk, %s uploaded) streamed to %s", name, humanBytes(res.Size), humanBytes(uploaded), t.Name)
	if !t.NoDelete {
		r.pruneRemoteImages(ctx, b, *t, r.Cfg.ServerName+"-"+j.ID+"-", j.KeepImages)
	}
	return nil
}

func (r *Runner) pruneRemoteImages(ctx context.Context, b *storage.S3Bucket, t config.S3Target, namePrefix string, keep int) {
	objs, err := b.ListInfo(ctx, remotePrefix(t, r.Cfg.ServerName, "images")+"/")
	if err != nil {
		return
	}
	var keys []string
	for _, o := range objs {
		if strings.HasPrefix(path.Base(o.Key), namePrefix) && strings.HasSuffix(o.Key, ".img.zst") {
			keys = append(keys, o.Key)
		}
	}
	sort.Strings(keys)
	for len(keys) > keep {
		_ = b.Delete(ctx, keys[0])
		_ = b.Delete(ctx, keys[0]+".json")
		keys = keys[1:]
	}
}

// ImageMeta is stored next to each streamed image as <name>.json.
type ImageMeta struct {
	Server   string    `json:"server"`
	Device   string    `json:"device"`
	DiskSize int64     `json:"disk_size"`
	Firmware string    `json:"firmware"` // "uefi" or "bios"
	Created  time.Time `json:"created"`
}

// remoteImages lists streamed images in every target.
func (r *Runner) remoteImages(ctx context.Context) []ImageInfo {
	var out []ImageInfo
	for _, t := range r.Cfg.Targets {
		b, err := storage.NewS3(t)
		if err != nil {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		objs, err := b.ListInfo(cctx, remotePrefix(t, r.Cfg.ServerName, "images")+"/")
		cancel()
		if err != nil {
			continue
		}
		for _, o := range objs {
			if !strings.HasSuffix(o.Key, ".img.zst") {
				continue
			}
			out = append(out, ImageInfo{Name: path.Base(o.Key), Size: o.Size, Created: o.Modified, Source: t.Name})
		}
	}
	return out
}

// fetchImage downloads and expands a streamed image into a sparse raw file.
func (r *Runner) fetchImage(ctx context.Context, img ImageInfo, dst string) error {
	t := r.target(img.Source)
	if t == nil {
		return fmt.Errorf("no target %s", img.Source)
	}
	b, err := storage.NewS3(*t)
	if err != nil {
		return err
	}
	rc, err := b.Open(ctx, remotePrefix(*t, r.Cfg.ServerName, "images")+"/"+img.Name)
	if err != nil {
		return err
	}
	defer rc.Close()
	r.setProgress(ExportID, "Downloading "+img.Name+" from "+img.Source, 0, 0)
	_, err = block.Expand(ctx, rc, dst)
	return err
}
