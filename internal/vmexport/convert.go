// Package vmexport turns a disk image into a VM disk for Proxmox, VMware,
// Hyper-V or VirtualBox, and can push it straight to a Proxmox host.
package vmexport

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// Format is a hypervisor disk format.
type Format string

const (
	QCOW2 Format = "qcow2" // Proxmox / KVM
	VMDK  Format = "vmdk"  // VMware (ESXi, Workstation, Fusion)
	VHDX  Format = "vhdx"  // Hyper-V
	VDI   Format = "vdi"   // VirtualBox
	Raw   Format = "raw"
)

// Ext is the usual file extension for a format.
func (f Format) Ext() string {
	if f == Raw {
		return "img"
	}
	return string(f)
}

// ParseFormat accepts user input like "qcow2" or ".VMDK".
func ParseFormat(s string) (Format, error) {
	f := Format(strings.TrimPrefix(strings.ToLower(s), "."))
	switch f {
	case QCOW2, VMDK, VHDX, VDI, Raw:
		return f, nil
	case "img":
		return Raw, nil
	}
	return "", fmt.Errorf("unknown disk format %q (want qcow2, vmdk, vhdx, vdi or raw)", s)
}

// FormatOf guesses a disk file's format from its extension.
func FormatOf(path string) Format {
	switch {
	case strings.HasSuffix(path, ".qcow2"):
		return QCOW2
	case strings.HasSuffix(path, ".vmdk"):
		return VMDK
	case strings.HasSuffix(path, ".vhdx"):
		return VHDX
	case strings.HasSuffix(path, ".vdi"):
		return VDI
	}
	return Raw
}

// ConvertArgs builds the qemu-img command line. Exposed for tests.
func ConvertArgs(src, dst string, to Format) []string {
	args := []string{"convert", "-p", "-f", string(FormatOf(src)), "-O", string(to)}
	switch to {
	case VMDK:
		// streamOptimized is what ESXi/OVF imports expect; it is also compressed.
		args = append(args, "-o", "subformat=streamOptimized,adapter_type=lsilogic")
	case VHDX:
		args = append(args, "-o", "subformat=dynamic")
	case QCOW2:
		args = append(args, "-o", "compat=1.1,lazy_refcounts=on")
	}
	return append(args, src, dst)
}

// Convert runs qemu-img. qemu-img ships with the agent package
// (qemu-utils on Linux, the qemu-img Windows build on Windows).
func Convert(ctx context.Context, qemuImg, src, dst string, to Format) error {
	if qemuImg == "" {
		qemuImg = "qemu-img"
	}
	if FormatOf(src) == to {
		return fmt.Errorf("source is already %s", to)
	}
	out, err := exec.CommandContext(ctx, qemuImg, ConvertArgs(src, dst, to)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("qemu-img convert: %v: %s", err, out)
	}
	return nil
}
