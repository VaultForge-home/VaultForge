package vmexport

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Proxmox pushes a qcow2 disk to a Proxmox VE host and creates a VM from it.
//
// It needs Proxmox VE 8.2+ (the "import" storage content type) and an API
// token. Give the token a dedicated role with only:
// VM.Allocate, VM.Config.*, Datastore.AllocateSpace, Datastore.AllocateTemplate.
type Proxmox struct {
	BaseURL     string // https://pve.hardy.internal:8006
	TokenID     string // user@pve!vaultforge
	TokenSecret string
	Node        string // pve
	// ImportStorage must allow the "import" content type (e.g. "local").
	ImportStorage string
	// DiskStorage is where the VM disk ends up (e.g. "local-lvm").
	DiskStorage string
	Bridge      string // vmbr0
	// InsecureTLS accepts the self-signed cert Proxmox ships with.
	InsecureTLS bool
	HTTP        *http.Client
}

// ProxmoxVM is the VM to create.
type ProxmoxVM struct {
	VMID     int
	Name     string
	Cores    int
	MemoryMB int
	UEFI     bool
}

func (p *Proxmox) client() *http.Client {
	if p.HTTP != nil {
		return p.HTTP
	}
	return &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: p.InsecureTLS}, //nolint:gosec // user opt-in for self-signed PVE
	}}
}

func (p *Proxmox) do(req *http.Request) (json.RawMessage, error) {
	req.Header.Set("Authorization", "PVEAPIToken="+p.TokenID+"="+p.TokenSecret)
	resp, err := p.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("proxmox %s %s: %s: %s", req.Method, req.URL.Path, resp.Status, strings.TrimSpace(string(body)))
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, err
	}
	return env.Data, nil
}

// Upload streams the disk into the import storage without loading it in memory.
func (p *Proxmox) Upload(ctx context.Context, diskPath string) (volume string, err error) {
	f, err := os.Open(diskPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	name := filepath.Base(diskPath)

	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		err := mw.WriteField("content", "import")
		if err == nil {
			var part io.Writer
			if part, err = mw.CreateFormFile("filename", name); err == nil {
				_, err = io.Copy(part, f)
			}
		}
		if err == nil {
			err = mw.Close()
		}
		pw.CloseWithError(err)
	}()

	u := fmt.Sprintf("%s/api2/json/nodes/%s/storage/%s/upload", p.BaseURL, p.Node, p.ImportStorage)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, pr)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if _, err := p.do(req); err != nil {
		return "", err
	}
	return p.ImportStorage + ":import/" + name, nil
}

// CreateVMParams builds the form for POST /nodes/{node}/qemu. Exposed for tests.
func (p *Proxmox) CreateVMParams(vm ProxmoxVM, importVolume string) url.Values {
	if vm.Cores == 0 {
		vm.Cores = 2
	}
	if vm.MemoryMB == 0 {
		vm.MemoryMB = 2048
	}
	bridge := p.Bridge
	if bridge == "" {
		bridge = "vmbr0"
	}
	v := url.Values{}
	v.Set("vmid", strconv.Itoa(vm.VMID))
	v.Set("name", vm.Name)
	v.Set("cores", strconv.Itoa(vm.Cores))
	v.Set("memory", strconv.Itoa(vm.MemoryMB))
	v.Set("ostype", "l26")
	v.Set("scsihw", "virtio-scsi-single")
	v.Set("scsi0", fmt.Sprintf("%s:0,import-from=%s,iothread=1,discard=on", p.DiskStorage, importVolume))
	v.Set("boot", "order=scsi0")
	v.Set("net0", "virtio,bridge="+bridge)
	v.Set("agent", "enabled=1")
	if vm.UEFI {
		v.Set("bios", "ovmf")
		v.Set("machine", "q35")
		v.Set("efidisk0", p.DiskStorage+":1,efitype=4m,pre-enrolled-keys=0")
	}
	return v
}

// CreateVM creates the VM (left powered off) and returns the Proxmox task id.
func (p *Proxmox) CreateVM(ctx context.Context, vm ProxmoxVM, importVolume string) (string, error) {
	u := fmt.Sprintf("%s/api2/json/nodes/%s/qemu", p.BaseURL, p.Node)
	form := p.CreateVMParams(vm, importVolume)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	data, err := p.do(req)
	if err != nil {
		return "", err
	}
	var task string
	_ = json.Unmarshal(data, &task)
	return task, nil
}

// Migrate uploads a qcow2 and creates the VM in one go.
func (p *Proxmox) Migrate(ctx context.Context, qcow2Path string, vm ProxmoxVM) (string, error) {
	vol, err := p.Upload(ctx, qcow2Path)
	if err != nil {
		return "", fmt.Errorf("upload disk: %w", err)
	}
	return p.CreateVM(ctx, vm, vol)
}
