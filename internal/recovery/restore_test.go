package recovery

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const lsblkJSON = `{"blockdevices":[
 {"name":"sda","path":"/dev/sda","type":"disk","size":171798691840,"model":"QEMU HARDDISK","fstype":null,"mountpoint":null,"children":[
   {"name":"sda1","path":"/dev/sda1","type":"part","size":1048576,"fstype":null},
   {"name":"sda2","path":"/dev/sda2","type":"part","size":536870912,"fstype":"vfat"},
   {"name":"sda3","path":"/dev/sda3","type":"part","size":2147483648,"fstype":"ext4"},
   {"name":"sda4","path":"/dev/sda4","type":"part","size":167503724544,"fstype":"LVM2_member","children":[
     {"name":"ubuntu--vg-ubuntu--lv","path":"/dev/mapper/ubuntu--vg-ubuntu--lv","type":"lvm","size":100000000000,"fstype":"ext4"}]}]},
 {"name":"sr0","path":"/dev/sr0","type":"rom","size":536870912,"model":"QEMU DVD-ROM","fstype":"iso9660","mountpoint":"/run/live/medium"},
 {"name":"sdb","path":"/dev/sdb","type":"disk","size":32000000000,"model":"USB","children":[
   {"name":"sdb1","path":"/dev/sdb1","type":"part","size":600000000,"fstype":"iso9660","mountpoint":"/run/live/medium"}]}
]}`

func TestCandidatesFindsLVMRoot(t *testing.T) {
	devs, err := parseLsblk([]byte(lsblkJSON))
	if err != nil {
		t.Fatal(err)
	}
	c := candidates(devs, "/dev/sda")
	if len(c) != 2 {
		t.Fatalf("candidates %+v", c)
	}
	lv := c[1]
	if lv.Dev != "/dev/mapper/ubuntu--vg-ubuntu--lv" || !lv.LVM || lv.Partition != "/dev/sda4" {
		t.Fatalf("LVM root wrong: %+v", lv)
	}
}

func TestDisksSkipsBootMedium(t *testing.T) {
	devs, _ := parseLsblk([]byte(lsblkJSON))
	ds := disksFrom(devs, devs, "/dev/sdb1")
	if len(ds) != 2 {
		t.Fatalf("disks %+v", ds)
	}
	if ds[0].IsMedium || ds[0].Empty || ds[0].Model != "QEMU HARDDISK" {
		t.Fatalf("sda: %+v", ds[0])
	}
	if !ds[1].IsMedium {
		t.Fatal("USB boot stick must be marked as the medium")
	}
}

func TestPartNumber(t *testing.T) {
	for in, want := range map[string]string{"/dev/sda4": "4", "/dev/nvme0n1p12": "12", "/dev/vda1": "1"} {
		if got, err := partNumber(in); err != nil || got != want {
			t.Errorf("%s: %q %v", in, got, err)
		}
	}
	if _, err := partNumber("/dev/sda"); err == nil {
		t.Error("whole disk accepted as a partition")
	}
}

func TestSwitchToDHCP(t *testing.T) {
	root := t.TempDir()
	np := filepath.Join(root, "etc", "netplan")
	os.MkdirAll(np, 0o755)
	os.MkdirAll(filepath.Join(root, "etc", "cloud"), 0o755)
	os.WriteFile(filepath.Join(np, "50-cloud-init.yaml"), []byte("network:\n  ethernets:\n    ens3:\n      addresses: [162.35.12.169/24]\n"), 0o600)
	os.WriteFile(filepath.Join(np, "60-other.yaml"), []byte("network:\n  version: 2\n"), 0o600)
	changed, err := SwitchToDHCP(root)
	if err != nil || !changed {
		t.Fatalf("%v %v", changed, err)
	}
	if _, err := os.Stat(filepath.Join(np, "50-cloud-init.yaml")); !os.IsNotExist(err) {
		t.Fatal("static config still active")
	}
	if _, err := os.Stat(filepath.Join(np, "60-other.yaml")); err != nil {
		t.Fatal("non-static config should be left alone")
	}
	b, _ := os.ReadFile(filepath.Join(np, "99-vaultforge-dhcp.yaml"))
	if !strings.Contains(string(b), "dhcp4: true") {
		t.Fatal("no DHCP config written")
	}
	if changed, _ := SwitchToDHCP(root); changed {
		t.Fatal("second run should find nothing static")
	}
}

func TestDropLocalRepo(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "etc", "vaultforge"), 0o755)
	os.WriteFile(filepath.Join(root, "etc", "vaultforge", "vaultforge.yaml"), []byte("server_name: game-vps\nlocal: {path: /var/backups/vaultforge}\n"), 0o600)
	repo := filepath.Join(root, "var", "backups", "vaultforge", "game-vps", "files")
	os.MkdirAll(filepath.Join(repo, "data"), 0o755)
	os.WriteFile(filepath.Join(repo, "config"), []byte("x"), 0o600)
	if err := dropLocalRepo(root, "game-vps"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(repo); !os.IsNotExist(err) {
		t.Fatal("local repository not removed")
	}
	// A hostile config cannot point outside the mounted disk.
	os.WriteFile(filepath.Join(root, "etc", "vaultforge", "vaultforge.yaml"), []byte("server_name: ../../..\nlocal: {path: /x}\n"), 0o600)
	if err := dropLocalRepo(root, "x"); err == nil {
		t.Fatal("escaped the target root")
	}
}

func TestHostOf(t *testing.T) {
	for in, want := range map[string]string{
		"https://vpn.hardynetworks.net":       "vpn.hardynetworks.net",
		"https://vpn.hardynetworks.net:33073": "vpn.hardynetworks.net",
	} {
		if got := hostOf(in); got != want {
			t.Errorf("hostOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestKernelHasDriver(t *testing.T) {
	root := t.TempDir()
	k := filepath.Join(root, "usr", "lib", "modules", "7.0.0-14-generic")
	os.MkdirAll(filepath.Join(k, "kernel", "drivers", "scsi"), 0o755)
	os.WriteFile(filepath.Join(k, "kernel", "drivers", "scsi", "virtio_scsi.ko.zst"), nil, 0o644)
	os.WriteFile(filepath.Join(k, "modules.builtin"), []byte("kernel/drivers/ata/ahci.ko\n"), 0o644)
	for drv, want := range map[string]bool{"virtio_scsi": true, "ahci": true, "vmw_pvscsi": false} {
		if got := kernelHasDriver(root, drv); got != want {
			t.Errorf("%s: got %v want %v", drv, got, want)
		}
	}
	if !kernelHasDriver(t.TempDir(), "vmw_pvscsi") {
		t.Error("unknown layout should count as yes")
	}
}
