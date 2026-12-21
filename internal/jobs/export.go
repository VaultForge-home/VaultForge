package jobs

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/VaultForge-home/vaultforge/internal/vmexport"
)

// ExportID is the progress/history key for VM exports.
const ExportID = "export"

// ImageInfo is one stored disk image.
type ImageInfo struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	Created time.Time `json:"created"`
	Source  string    `json:"source"` // "local" or a target name
}

// LocalImages lists disk images in the local repository, newest first.
func (r *Runner) LocalImages() []ImageInfo {
	dir := filepath.Join(r.ServerDir(), "images")
	entries, _ := os.ReadDir(dir)
	var out []ImageInfo
	for _, e := range entries {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".partial") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, ImageInfo{Name: e.Name(), Size: info.Size(), Created: info.ModTime(), Source: "local"})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out
}

// Images lists disk images available for export, local and streamed, newest first.
func (r *Runner) Images(ctx context.Context) []ImageInfo {
	all := append(r.LocalImages(), r.remoteImages(ctx)...)
	sort.Slice(all, func(i, j int) bool { return all[i].Created.After(all[j].Created) })
	return all
}

// ExportRequest is POST /v1/export.
type ExportRequest struct {
	Image string `json:"image"` // file name from LocalImages, or "latest"
	// To is "proxmox" (push and create a VM) or "ova" (VMware file to download).
	To      string             `json:"to"`
	Proxmox *ProxmoxTarget     `json:"proxmox,omitempty"`
	VM      vmexport.ProxmoxVM `json:"vm"`
}

// ProxmoxTarget carries the Proxmox API details from the app's vault.
type ProxmoxTarget struct {
	BaseURL       string `json:"base_url"`
	TokenID       string `json:"token_id"`
	TokenSecret   string `json:"token_secret"`
	Node          string `json:"node"`
	ImportStorage string `json:"import_storage"`
	DiskStorage   string `json:"disk_storage"`
	Bridge        string `json:"bridge"`
	InsecureTLS   bool   `json:"insecure_tls"`
}

var safeName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// Export turns a stored disk image into a Proxmox VM or a VMware .ova.
func (r *Runner) Export(ctx context.Context, req ExportRequest) (Run, error) {
	if req.To != "proxmox" && req.To != "ova" {
		return Run{}, errors.New(`"to" must be proxmox or ova`)
	}
	if req.To == "proxmox" && (req.Proxmox == nil || req.Proxmox.BaseURL == "" || req.VM.VMID == 0) {
		return Run{}, errors.New("Proxmox details and a VM ID are required")
	}
	r.mu.Lock()
	if len(r.running) > 0 {
		r.mu.Unlock()
		return Run{}, ErrBusy
	}
	r.running[ExportID] = true
	r.progress[ExportID] = &Progress{Phase: "Starting", Started: time.Now()}
	r.mu.Unlock()
	run := Run{JobID: ExportID, Kind: "export-" + req.To, Started: time.Now(), Status: Running}

	msg, err := r.export(ctx, req)
	r.mu.Lock()
	delete(r.running, ExportID)
	delete(r.progress, ExportID)
	r.mu.Unlock()
	if err != nil {
		run.Status, run.Message = Failed, err.Error()
	} else {
		run.Status, run.Message = Succeeded, msg
	}
	run.Finished = time.Now()
	r.record(run)
	return run, err
}

func (r *Runner) export(ctx context.Context, req ExportRequest) (string, error) {
	imgs := r.Images(ctx)
	if len(imgs) == 0 {
		return "", errors.New("this server has no disk images yet; run an image job first")
	}
	img := imgs[0]
	if req.Image != "" && req.Image != "latest" {
		if !safeName.MatchString(req.Image) {
			return "", errors.New("bad image name")
		}
		found := false
		for _, i := range imgs {
			if i.Name == req.Image {
				img, found = i, true
			}
		}
		if !found {
			return "", fmt.Errorf("no image named %s", req.Image)
		}
	}
	work := filepath.Join(r.Cfg.DataDir, "tmp")
	if err := os.MkdirAll(work, 0o700); err != nil {
		return "", err
	}
	base := strings.TrimSuffix(strings.TrimSuffix(img.Name, ".zst"), filepath.Ext(strings.TrimSuffix(img.Name, ".zst")))
	src := filepath.Join(r.ServerDir(), "images", img.Name)
	if img.Source != "local" {
		src = filepath.Join(work, base+".img")
		defer os.Remove(src)
		if err := r.fetchImage(ctx, img, src); err != nil {
			return "", err
		}
	}
	name := req.VM.Name
	if name == "" {
		name = r.Cfg.ServerName
	}

	switch req.To {
	case "proxmox":
		disk := src
		if vmexport.FormatOf(src) != vmexport.QCOW2 {
			r.setProgress(ExportID, "Converting to qcow2", 0, 0)
			disk = filepath.Join(work, base+".qcow2")
			defer os.Remove(disk)
			if err := vmexport.Convert(ctx, r.QemuImg, src, disk, vmexport.QCOW2); err != nil {
				return "", err
			}
		}
		p := req.Proxmox
		px := &vmexport.Proxmox{BaseURL: p.BaseURL, TokenID: p.TokenID, TokenSecret: p.TokenSecret, Node: p.Node,
			ImportStorage: p.ImportStorage, DiskStorage: p.DiskStorage, Bridge: p.Bridge, InsecureTLS: p.InsecureTLS}
		r.setProgress(ExportID, "Uploading to Proxmox and creating VM "+fmt.Sprint(req.VM.VMID), 0, 0)
		req.VM.Name = name
		task, err := px.Migrate(ctx, disk, req.VM)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("VM %d (%s) created on %s, powered off (task %s)", req.VM.VMID, name, p.Node, task), nil

	default: // ova
		r.setProgress(ExportID, "Converting to VMware vmdk", 0, 0)
		vmdk := filepath.Join(work, name+".vmdk")
		defer os.Remove(vmdk)
		if err := vmexport.Convert(ctx, r.QemuImg, src, vmdk, vmexport.VMDK); err != nil {
			return "", err
		}
		vi, err := os.Stat(vmdk)
		if err != nil {
			return "", err
		}
		ovf, err := vmexport.OVF(vmexport.VMSpec{Name: name, CPUs: req.VM.Cores, MemoryMB: req.VM.MemoryMB,
			DiskFile: name + ".vmdk", DiskSize: rawSize(src, img.Size), FileSize: vi.Size(), UEFI: req.VM.UEFI})
		if err != nil {
			return "", err
		}
		r.setProgress(ExportID, "Packing .ova", 0, 0)
		if err := os.MkdirAll(r.RestoreDir(), 0o700); err != nil {
			return "", err
		}
		out := name + "-" + time.Now().Format("20060102-150405") + ".ova"
		if err := writeOVA(filepath.Join(r.RestoreDir(), out), name, ovf, vmdk); err != nil {
			return "", err
		}
		return "ready to download: " + out, nil
	}
}

// rawSize is the disk's logical size; for raw images that's the file size.
func rawSize(path string, fallback int64) int64 {
	if vmexport.FormatOf(path) == vmexport.Raw {
		if st, err := os.Stat(path); err == nil {
			return st.Size()
		}
	}
	return fallback
}

// writeOVA writes an OVA: a tar with the .ovf first, then the disk.
func writeOVA(out, name string, ovf []byte, vmdk string) error {
	f, err := os.OpenFile(out, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(f)
	err = tw.WriteHeader(&tar.Header{Name: name + ".ovf", Mode: 0o644, Size: int64(len(ovf)), ModTime: time.Now()})
	if err == nil {
		_, err = tw.Write(ovf)
	}
	if err == nil {
		var d *os.File
		if d, err = os.Open(vmdk); err == nil {
			defer d.Close()
			st, _ := d.Stat()
			if err = tw.WriteHeader(&tar.Header{Name: name + ".vmdk", Mode: 0o644, Size: st.Size(), ModTime: time.Now()}); err == nil {
				_, err = io.Copy(tw, d)
			}
		}
	}
	if cerr := tw.Close(); err == nil {
		err = cerr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
