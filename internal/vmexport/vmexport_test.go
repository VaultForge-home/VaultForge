package vmexport

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseFormat(t *testing.T) {
	for in, want := range map[string]Format{"qcow2": QCOW2, ".VMDK": VMDK, "img": Raw, "vhdx": VHDX} {
		got, err := ParseFormat(in)
		if err != nil || got != want {
			t.Errorf("ParseFormat(%q) = %v, %v", in, got, err)
		}
	}
	if _, err := ParseFormat("iso"); err == nil {
		t.Error("expected error for iso")
	}
}

func TestConvertArgsVMDK(t *testing.T) {
	args := strings.Join(ConvertArgs("a.raw", "a.vmdk", VMDK), " ")
	if !strings.Contains(args, "-O vmdk") || !strings.Contains(args, "streamOptimized") {
		t.Fatalf("bad args: %s", args)
	}
}

func TestOVF(t *testing.T) {
	b, err := OVF(VMSpec{Name: "mail-vps", DiskFile: "mail-vps.vmdk", DiskSize: 80 << 30, FileSize: 9 << 30, UEFI: true})
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{`ovf:href="mail-vps.vmdk"`, "VmxNet3", `vmw:value="efi"`, "<Name>mail-vps</Name>"} {
		if !strings.Contains(s, want) {
			t.Errorf("OVF missing %q", want)
		}
	}
}

func TestProxmoxMigrate(t *testing.T) {
	var uploaded, created bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "PVEAPIToken=vf@pve!tok=secret" {
			t.Errorf("auth header = %q", got)
		}
		switch r.URL.Path {
		case "/api2/json/nodes/pve/storage/local/upload":
			f, h, err := r.FormFile("filename")
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(f)
			uploaded = h.Filename == "disk.qcow2" && string(b) == "QFI" && r.FormValue("content") == "import"
			io.WriteString(w, `{"data":"UPID:upload"}`)
		case "/api2/json/nodes/pve/qemu":
			r.ParseForm()
			created = r.FormValue("vmid") == "210" &&
				r.FormValue("scsi0") == "local-lvm:0,import-from=local:import/disk.qcow2,iothread=1,discard=on" &&
				r.FormValue("bios") == "ovmf"
			io.WriteString(w, `{"data":"UPID:create"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	disk := filepath.Join(t.TempDir(), "disk.qcow2")
	os.WriteFile(disk, []byte("QFI"), 0o600)
	p := &Proxmox{BaseURL: srv.URL, TokenID: "vf@pve!tok", TokenSecret: "secret", Node: "pve", ImportStorage: "local", DiskStorage: "local-lvm", HTTP: srv.Client()}
	task, err := p.Migrate(context.Background(), disk, ProxmoxVM{VMID: 210, Name: "mail-vps", UEFI: true})
	if err != nil {
		t.Fatal(err)
	}
	if !uploaded || !created || task != "UPID:create" {
		t.Fatalf("uploaded=%v created=%v task=%q", uploaded, created, task)
	}
}
