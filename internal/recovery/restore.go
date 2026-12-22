package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/VaultForge-home/vaultforge/internal/config"
	"github.com/VaultForge-home/vaultforge/internal/engine/block"
	"github.com/VaultForge-home/vaultforge/internal/engine/files"
	"github.com/VaultForge-home/vaultforge/internal/jobs"
	"github.com/VaultForge-home/vaultforge/internal/storage"
)

// Request is POST /v1/recovery/restore.
type Request struct {
	Server  string `json:"server"`
	Disk    string `json:"disk"`
	Source  string `json:"source"` // target name; default the first
	Image   string `json:"image"`  // image name or "latest"
	Grow    bool   `json:"grow"`
	DHCP    bool   `json:"dhcp"` // switch a static network config to DHCP
	Confirm string `json:"confirm"`
}

// Image is a streamed disk image of a server.
type Image struct {
	Name    string         `json:"name"`
	Source  string         `json:"source"`
	Size    int64          `json:"size"` // compressed
	Created time.Time      `json:"created"`
	Meta    jobs.ImageMeta `json:"meta"`
	HasMeta bool           `json:"has_meta"`
}

// Progress of the restore, shown on the console and in the app.
type Progress struct {
	Step    int     `json:"step"` // 1..6
	Label   string  `json:"label"`
	Percent float64 `json:"percent"`
	Done    bool    `json:"done"`
	Error   string  `json:"error,omitempty"`
	Note    string  `json:"note,omitempty"`
}

// Restorer runs restores on a recovery console.
type Restorer struct {
	Cfg    *Config
	Restic string // restic binary
	OnLog  func(string)

	mu      sync.Mutex
	prog    *Progress
	running bool
}

// Progress returns the current or last restore state.
func (r *Restorer) Progress() *Progress {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.prog == nil {
		return nil
	}
	p := *r.prog
	return &p
}

func (r *Restorer) set(step int, label string, pct float64) {
	r.mu.Lock()
	r.prog = &Progress{Step: step, Label: label, Percent: pct}
	r.mu.Unlock()
}

func (r *Restorer) log(format string, a ...any) {
	if r.OnLog != nil {
		r.OnLog(fmt.Sprintf(format, a...))
	}
}

func (r *Restorer) target(name string) (*config.S3Target, error) {
	if len(r.Cfg.Targets) == 0 {
		return nil, errors.New("no S3 targets in the recovery config")
	}
	for i := range r.Cfg.Targets {
		if name == "" || r.Cfg.Targets[i].Name == name {
			return &r.Cfg.Targets[i], nil
		}
	}
	return nil, fmt.Errorf("no target named %s", name)
}

// Images lists a server's streamed images in a target, newest first.
func (r *Restorer) Images(ctx context.Context, server, source string) ([]Image, error) {
	t, err := r.target(source)
	if err != nil {
		return nil, err
	}
	b, err := storage.NewS3(*t)
	if err != nil {
		return nil, err
	}
	prefix := strings.Trim(path.Join(t.Prefix, server, "images"), "/") + "/"
	objs, err := b.ListInfo(ctx, prefix)
	if err != nil {
		return nil, err
	}
	var out []Image
	for _, o := range objs {
		if !strings.HasSuffix(o.Key, ".img.zst") {
			continue
		}
		img := Image{Name: path.Base(o.Key), Source: t.Name, Size: o.Size, Created: o.Modified}
		if data, err := b.Get(ctx, o.Key+".json"); err == nil && json.Unmarshal(data, &img.Meta) == nil {
			img.HasMeta = true
		}
		out = append(out, img)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, nil
}

// Start validates a request and runs it in the background.
func (r *Restorer) Start(req Request) error {
	if req.Confirm != req.Server {
		return fmt.Errorf("type the server name (%s) to confirm", req.Server)
	}
	if _, ok := r.Cfg.Servers[req.Server]; !ok {
		return fmt.Errorf("this ISO has no key for %s; create a new recovery ISO in the app", req.Server)
	}
	disks, err := Disks(context.Background())
	if err != nil {
		return err
	}
	var disk *Disk
	for i := range disks {
		if disks[i].Path == req.Disk {
			disk = &disks[i]
		}
	}
	if disk == nil {
		return fmt.Errorf("no disk %s", req.Disk)
	}
	if disk.IsMedium {
		return errors.New("that is the disk this console booted from")
	}
	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return errors.New("a restore is already running")
	}
	r.running = true
	r.prog = &Progress{Step: 0, Label: "Starting"}
	r.mu.Unlock()
	go func() {
		err := r.run(context.Background(), req, *disk)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.running = false
		if err != nil {
			r.prog.Error = err.Error()
			r.log("RESTORE FAILED: %v", err)
			return
		}
		r.prog.Done = true
	}()
	return nil
}

func run(ctx context.Context, name string, args ...string) error {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (r *Restorer) run(ctx context.Context, req Request, disk Disk) error {
	t, err := r.target(req.Source)
	if err != nil {
		return err
	}
	imgs, err := r.Images(ctx, req.Server, t.Name)
	if err != nil {
		return err
	}
	if len(imgs) == 0 {
		return fmt.Errorf("%s has no disk images in %s; enable the weekly disk image in the app first", req.Server, t.Name)
	}
	img := imgs[0]
	if req.Image != "" && req.Image != "latest" {
		found := false
		for _, i := range imgs {
			if i.Name == req.Image {
				img, found = i, true
			}
		}
		if !found {
			return fmt.Errorf("no image %s", req.Image)
		}
	}
	if img.HasMeta && img.Meta.DiskSize > disk.Size {
		return fmt.Errorf("%s is %d GB but the image needs %d GB", disk.Path, disk.Size>>30, img.Meta.DiskSize>>30)
	}

	// 1. Write the image.
	r.set(1, "Writing disk image "+img.Name, 0)
	r.log("Writing %s onto %s", img.Name, disk.Path)
	// Zero thin/SSD disks fast. Where discard is unsupported the disk may
	// still hold old data, so zero areas of the image are checked and written.
	discarded := exec.CommandContext(ctx, "blkdiscard", "-f", disk.Path).Run() == nil
	expand := block.ExpandTo
	if !discarded {
		r.log("Disk can't be discarded; zero areas will be checked as they are written")
		expand = block.ExpandToDirty
	}
	b, err := storage.NewS3(*t)
	if err != nil {
		return err
	}
	rc, err := b.Open(ctx, strings.Trim(path.Join(t.Prefix, req.Server, "images"), "/")+"/"+img.Name)
	if err != nil {
		return err
	}
	dev, err := os.OpenFile(disk.Path, os.O_WRONLY, 0)
	if err != nil {
		rc.Close()
		return err
	}
	total := img.Meta.DiskSize
	_, err = expand(ctx, rc, dev, func(done int64) {
		if total > 0 {
			r.set(1, "Writing disk image "+img.Name, float64(done)/float64(total)*100)
		}
	})
	rc.Close()
	if cerr := dev.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("write image: %w", err)
	}
	_ = run(ctx, "sync")
	_ = run(ctx, "partprobe", disk.Path)
	_ = run(ctx, "sgdisk", "-e", disk.Path) // move a GPT backup header to the end of a bigger disk
	_ = run(ctx, "partprobe", disk.Path)
	time.Sleep(2 * time.Second)

	// 2. Find (and grow) the root filesystem.
	r.set(2, "Finding the system partition", 0)
	_ = run(ctx, "vgchange", "-ay")
	root, err := findRoot(ctx, disk.Path)
	if err != nil {
		return err
	}
	r.log("System partition: %s (%s)", root.Dev, root.FSType)
	mnt := "/mnt/vf-target"
	if req.Grow {
		r.set(2, "Growing the system partition to fill the disk", 0)
		if note := grow(ctx, disk.Path, root); note != "" {
			r.log("Grow: %s", note)
		}
	}
	if err := os.MkdirAll(mnt, 0o755); err != nil {
		return err
	}
	if err := run(ctx, "mount", root.Dev, mnt); err != nil {
		return err
	}
	defer func() {
		_ = run(context.Background(), "sync")
		_ = run(context.Background(), "umount", "-R", mnt)
	}()
	if req.Grow && root.FSType == "xfs" && !root.LVM {
		_ = run(ctx, "xfs_growfs", mnt)
	}
	if req.Grow && root.FSType == "btrfs" && !root.LVM {
		_ = run(ctx, "btrfs", "filesystem", "resize", "max", mnt)
	}

	// 3. Lay the newest file backup on top.
	r.set(3, "Laying the newest file backup on top", 0)
	keyFile, err := os.CreateTemp("", "vf-key-")
	if err != nil {
		return err
	}
	keyFile.WriteString(r.Cfg.Servers[req.Server])
	keyFile.Close()
	defer os.Remove(keyFile.Name())
	rs := jobs.RemoteRestic(&config.Config{Restic: config.ResticSettings{Binary: r.Restic, PasswordFile: keyFile.Name()}}, *t, req.Server)
	rs.OnStatus = func(st files.Status) {
		r.set(3, "Laying the newest file backup on top", st.Fraction()*100)
	}
	// The live system runs in RAM: keep restic's cache on the target disk
	// (removed again below) and make it return memory sooner.
	cache := filepath.Join(mnt, ".vaultforge-restic-cache")
	os.MkdirAll(cache, 0o700)
	defer os.RemoveAll(cache)
	rs.Env = append(rs.Env, "RESTIC_CACHE_DIR="+cache, "GOGC=50")
	// The disk image keeps sizes and modification times, so files that did
	// not change since the image are skipped without reading them.
	rs.Overwrite = "if-changed"
	if err := rs.Restore(ctx, "latest", mnt, nil, jobs.SystemExcludes); err != nil {
		return fmt.Errorf("restore files: %w", err)
	}

	// 4. Make it boot here.
	r.set(4, "Checking network and backup settings", 0)
	note := ""
	if req.DHCP {
		if switched, err := SwitchToDHCP(mnt); err == nil && switched {
			note = "Static network settings were switched to DHCP (old ones kept in /etc/netplan/vaultforge-disabled)."
		}
	}
	// The image's initramfs only has the disk drivers of the old hardware
	// (e.g. VirtIO); rebuild it with all drivers so it boots on this machine.
	r.log("Rebuilding the boot image (initramfs) with drivers for any hardware…")
	if err := rebuildInitramfs(ctx, mnt); err != nil {
		r.log("Note: could not rebuild the initramfs: %v", err)
		note += " The boot image could not be rebuilt for this hardware; if it hangs at boot, put the disk on a SATA controller."
	} else {
		r.log("✓ Boot image rebuilt")
	}
	// The restored kernel may have no driver for this machine's disk
	// controller (a VPS kernel on ESXi's VMware Paravirtual, say).
	if drv := diskDriver(disk.Path); drv != "" && !kernelHasDriver(mnt, drv) {
		r.log("Note: the restored kernel has no %s driver", drv)
		note += fmt.Sprintf(" The restored system has no driver for this disk controller (%s): move the disk to a SATA controller before starting it.", drv)
	}
	// The local repository on the image is older than S3: drop it, so the
	// agent downloads the full history from S3 before its next backup.
	if err := dropLocalRepo(mnt, req.Server); err != nil {
		r.log("Note: %v", err)
	}
	if img.HasMeta {
		note += " This server boots with " + strings.ToUpper(img.Meta.Firmware) + " firmware: set the VM to match."
	}
	r.mu.Lock()
	r.prog = &Progress{Step: 5, Label: "Done. Detach the ISO and start the machine.", Percent: 100, Note: strings.TrimSpace(note)}
	r.mu.Unlock()
	r.log("Restore of %s finished. %s", req.Server, note)
	return nil
}

// findRoot mounts each filesystem read-only and picks the one with
// /etc/os-release (the system partition).
func findRoot(ctx context.Context, disk string) (*rootCandidate, error) {
	devs, err := lsblk(ctx)
	if err != nil {
		return nil, err
	}
	probe := "/mnt/vf-probe"
	os.MkdirAll(probe, 0o755)
	for _, c := range candidates(devs, disk) {
		if run(ctx, "mount", "-o", "ro", c.Dev, probe) != nil {
			continue
		}
		_, err := os.Stat(filepath.Join(probe, "etc", "os-release"))
		_ = run(ctx, "umount", probe)
		if err == nil {
			c := c
			return &c, nil
		}
	}
	return nil, errors.New("no Linux system partition found on the restored disk")
}

// grow extends the root partition (and LVM / filesystem) into free space.
// It returns a note instead of failing: a restore that didn't grow still boots.
func grow(ctx context.Context, disk string, root *rootCandidate) string {
	if root.Partition == "" {
		return "no partition to grow"
	}
	n, err := partNumber(root.Partition)
	if err != nil {
		return err.Error()
	}
	if err := run(ctx, "growpart", disk, n); err != nil {
		return "partition not grown (it may not be the last one)"
	}
	_ = run(ctx, "partprobe", disk)
	if root.LVM {
		if err := run(ctx, "pvresize", root.Partition); err != nil {
			return err.Error()
		}
		if err := run(ctx, "lvextend", "-r", "-l", "+100%FREE", root.Dev); err != nil {
			return err.Error()
		}
		return ""
	}
	if strings.HasPrefix(root.FSType, "ext") {
		_ = run(ctx, "e2fsck", "-fy", root.Dev)
		if err := run(ctx, "resize2fs", root.Dev); err != nil {
			return err.Error()
		}
	}
	return "" // xfs and btrfs grow after mounting
}

// SwitchToDHCP disables netplan files with static addresses and adds one
// that uses DHCP on every Ethernet interface. Reports whether it changed.
func SwitchToDHCP(root string) (bool, error) {
	dir := filepath.Join(root, "etc", "netplan")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, nil // no netplan: leave the network alone
	}
	var static []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		if strings.Contains(string(b), "addresses:") {
			static = append(static, e.Name())
		}
	}
	if len(static) == 0 {
		return false, nil
	}
	disabled := filepath.Join(dir, "vaultforge-disabled")
	if err := os.MkdirAll(disabled, 0o755); err != nil {
		return false, err
	}
	for _, n := range static {
		if err := os.Rename(filepath.Join(dir, n), filepath.Join(disabled, n+".disabled")); err != nil {
			return false, err
		}
	}
	dhcp := "# Written by VaultForge recovery: this machine has a new network.\nnetwork:\n  version: 2\n  ethernets:\n    all-en:\n      match: {name: \"en*\"}\n      dhcp4: true\n    all-eth:\n      match: {name: \"eth*\"}\n      dhcp4: true\n"
	if err := os.WriteFile(filepath.Join(dir, "99-vaultforge-dhcp.yaml"), []byte(dhcp), 0o600); err != nil {
		return false, err
	}
	cloud := filepath.Join(root, "etc", "cloud", "cloud.cfg.d")
	if _, err := os.Stat(filepath.Dir(cloud)); err == nil {
		os.MkdirAll(cloud, 0o755)
		os.WriteFile(filepath.Join(cloud, "99-vaultforge-disable-network.cfg"), []byte("network: {config: disabled}\n"), 0o644)
	}
	return true, nil
}

// dropLocalRepo removes the server's local repository from the restored
// disk (path from its own agent config).
func dropLocalRepo(root, server string) error {
	b, err := os.ReadFile(filepath.Join(root, "etc", "vaultforge", "vaultforge.yaml"))
	if err != nil {
		return fmt.Errorf("no agent config on the restored disk")
	}
	var c struct {
		ServerName string `yaml:"server_name"`
		Local      struct {
			Path string `yaml:"path"`
		} `yaml:"local"`
	}
	if err := yaml.Unmarshal(b, &c); err != nil || c.Local.Path == "" {
		return fmt.Errorf("could not read the agent config")
	}
	if c.ServerName != "" {
		server = c.ServerName
	}
	repo := filepath.Join(root, filepath.Clean("/"+c.Local.Path), server, "files")
	if !strings.HasPrefix(repo, filepath.Clean(root)+string(os.PathSeparator)) {
		return fmt.Errorf("unsafe repository path")
	}
	return os.RemoveAll(repo)
}

// rebuildInitramfs regenerates every initramfs on the restored system
// without host-only driver selection, so the system finds its disk on
// different hardware (VirtIO on a VPS → SCSI/SATA/NVMe on ESXi, Proxmox or
// metal). The deferred umount -R of the target removes the mounts made here.
func rebuildInitramfs(ctx context.Context, root string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	for _, d := range []string{"dev", "proc", "sys", "run"} {
		if err := run(ctx, "mount", "--bind", "/"+d, filepath.Join(root, d)); err != nil {
			return err
		}
	}
	// /boot and /boot/efi may be separate partitions listed in fstab.
	if out, err := exec.CommandContext(ctx, "chroot", root, "findmnt", "--fstab", "-n", "-o", "TARGET").Output(); err == nil {
		for _, t := range strings.Fields(string(out)) {
			if t == "/boot" || t == "/boot/efi" {
				_ = run(ctx, "chroot", root, "mount", t)
			}
		}
	}
	has := func(bin string) bool {
		for _, d := range []string{"usr/bin", "usr/sbin", "bin", "sbin"} {
			if _, err := os.Stat(filepath.Join(root, d, bin)); err == nil {
				return true
			}
		}
		return false
	}
	switch {
	case has("dracut"):
		return run(ctx, "chroot", root, "dracut", "--force", "--no-hostonly", "--regenerate-all")
	case has("update-initramfs"):
		// initramfs-tools: MODULES=most includes the common storage drivers.
		conf := filepath.Join(root, "etc", "initramfs-tools", "conf.d", "zz-vaultforge-restore")
		if err := os.WriteFile(conf, []byte("MODULES=most\n"), 0o644); err != nil {
			return err
		}
		defer os.Remove(conf)
		return run(ctx, "chroot", root, "update-initramfs", "-u", "-k", "all")
	}
	return errors.New("neither dracut nor update-initramfs found")
}

// storageDrivers are kernel drivers that can sit under a disk.
var storageDrivers = map[string]bool{
	"vmw_pvscsi": true, "mptspi": true, "mptsas": true, "mpt3sas": true, "megaraid_sas": true,
	"hv_storvsc": true, "virtio_scsi": true, "virtio_blk": true, "nvme": true, "ahci": true,
	"ata_piix": true, "xen_blkfront": true, "BusLogic": true, "smartpqi": true, "hpsa": true,
}

// diskDriver names the controller driver of a disk such as /dev/sda, by
// walking its sysfs device path upwards to the first storage driver.
func diskDriver(dev string) string {
	p, err := filepath.EvalSymlinks(filepath.Join("/sys/block", filepath.Base(dev), "device"))
	if err != nil {
		return ""
	}
	for ; p != "/" && p != "."; p = filepath.Dir(p) {
		if d, err := os.Readlink(filepath.Join(p, "driver")); err == nil {
			if n := filepath.Base(d); storageDrivers[n] {
				return n
			}
		}
	}
	return ""
}

// kernelHasDriver reports whether any kernel on the restored system has the
// driver, built in or as a module. Unknown layouts count as yes.
func kernelHasDriver(root, drv string) bool {
	kernels, _ := filepath.Glob(filepath.Join(root, "usr", "lib", "modules", "*"))
	if len(kernels) == 0 {
		kernels, _ = filepath.Glob(filepath.Join(root, "lib", "modules", "*"))
	}
	if len(kernels) == 0 {
		return true
	}
	norm := func(s string) string { return strings.ReplaceAll(s, "-", "_") }
	want := norm(drv)
	for _, k := range kernels {
		if b, err := os.ReadFile(filepath.Join(k, "modules.builtin")); err == nil {
			for _, l := range strings.Split(string(b), "\n") {
				if norm(strings.TrimSuffix(filepath.Base(l), ".ko")) == want {
					return true
				}
			}
		}
		found := false
		filepath.WalkDir(filepath.Join(k, "kernel"), func(p string, d os.DirEntry, err error) error {
			if err != nil || found {
				return nil
			}
			n := d.Name()
			if i := strings.Index(n, ".ko"); i > 0 && norm(n[:i]) == want {
				found = true
			}
			return nil
		})
		if found {
			return true
		}
	}
	return false
}
