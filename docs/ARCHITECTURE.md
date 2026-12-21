# Architecture

## Goals

1. Restore a whole server, or a single file, quickly and reliably.
2. Keep three copies: a local repository, a home S3 (MinIO/Garage) and an off-site S3 (R2) that can't be deleted early.
3. Move any server into a local VM (Proxmox or VMware) with a few clicks.
4. Run on Linux and Windows servers, managed from a Windows desktop app.

## Components

### Agent (`cmd/vaultforge-agent`)

A single static Go binary per server. It runs as a systemd service or a Windows service (via `kardianos/service`) and as a CLI for one-off jobs. State lives in `data_dir`, including `history.json`.

### Files engine — `internal/engine/files`

It wraps **restic** instead of reinventing deduplication and encryption. restic gives us:

- content-defined chunking and dedup across snapshots
- AES-256 + Poly1305 encryption with a key that never leaves the server
- `check --read-data-subset` for random verification
- `--use-fs-snapshot` (VSS) on Windows for open files

VaultForge adds pre/post hooks (database dumps, pausing containers), GFS retention, scheduling, replication and the UI.

### Block engine — `internal/engine/block`

It copies a disk device into a raw image in 4 MiB chunks:

- `skip-zero`: all-zero chunks become holes in a sparse file. Reading it back gives the same bytes, but it is much smaller.
- `every-sector`: writes every chunk. This is a true sector-by-sector clone.

For a consistent copy of a running system, image a snapshot:

- **Linux:** an LVM snapshot (`LVMSnapshot`), or `fsfreeze` for a short window, or rescue mode with the disk unmounted.
- **Windows:** VSS (planned, milestone 5).

The raw image is then converted with `qemu-img` (`internal/vmexport`).

Planned: a `used-blocks` mode that reads the filesystem's allocation bitmap (ext4/xfs/NTFS) to skip free space that isn't zeroed.

### Replication — `internal/storage`

`Mirror(localDir → bucket)` uploads any file the bucket doesn't have yet (same key and same size means it's already there). Repository files are immutable, so this is safe and resumable:

- `.partial` and `.lock` files are never uploaded.
- `no_delete: true` keeps pruned files remotely. Use it with a bucket lock.
- Large images upload as 64 MiB multipart parts.
- `bandwidth_limit_mbps` throttles uploads.

A failed target makes the run a **warning**, not a failure: the local copy is still good.

### VM export — `internal/vmexport`

| Target | Disk | Extras |
|---|---|---|
| Proxmox | qcow2 | Upload to `import` storage + `POST /nodes/{node}/qemu` with `import-from` (PVE 8.2+), VirtIO SCSI/NIC, OVMF when UEFI |
| VMware | streamOptimized vmdk | OVF descriptor (PVSCSI, VMXNET3, EFI), optional .ova |
| Hyper-V | vhdx | — |
| VirtualBox | vdi | — |

Planned post-conversion fixups (milestone 4): mount the image, switch netplan to DHCP, disable cloud-init, cron, certbot and outbound mail, and inject VirtIO drivers for Windows guests.

### Management API — `internal/api`

JSON over HTTPS with **mutual TLS** (TLS 1.3, `RequireAndVerifyClientCert`).

| Method | Path | |
|---|---|---|
| GET | `/v1/status` | server info, jobs, last and next run |
| GET | `/v1/history` | last 100 runs |
| POST | `/v1/jobs/{id}/run` | start a job (202, then poll status) |
| GET | `/v1/snapshots` | restic restore points |

### Desktop app — `desktop/`

Wails v2 (Go backend + WebView2), with a vanilla-JS frontend. The Go side holds the client certificate and talks to every agent in parallel; the UI never sees keys. Settings live in `%APPDATA%\VaultForge\settings.json`.

## Local repository layout

```
<local.path>/<server_name>/
  files/                  restic repository (encrypted)
  images/
    mail-vps-weekly-image-20261220-030000.qcow2
    mail-vps-manual-block-20261221-190455.vmdk
```

S3 keys mirror this layout under the target's `prefix`.

## Why these choices

- **Go** builds static binaries for Linux and Windows, and has a strong S3 SDK and an easy service story.
- **restic** for file snapshots: years of real-world use, and its format is documented, so backups stay readable without VaultForge.
- **qemu-img** for conversion: the standard tool, and it supports every hypervisor format.
- **mTLS over NetBird:** no open ports on the internet, and no passwords to leak.
