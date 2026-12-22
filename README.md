<p align="center"><img src="assets/brand/vaultforge-lockup.svg" alt="VaultForge" width="640"></p>

# VaultForge

Self-hosted server backup with restore and VM migration.

- **Hybrid backups:** daily incremental, deduplicated and encrypted file snapshots, plus bootable whole-disk images.
- **Manual block-level backups:** copy the whole disk, sector by sector if you want, whenever you ask.
- **Three copies:** every backup lands in a **local repository** first (which you can download with WinSCP), then replicates to any number of **S3-compatible** targets: MinIO, Garage, Cloudflare R2, Backblaze B2, Wasabi or AWS.
- **Migrate to a VM:** turn any disk image into a Proxmox (`.qcow2`) or VMware (`.vmdk` + `.ovf`) VM. VaultForge can also push it straight to Proxmox and create the VM for you.
- **Linux and Windows:** one small Go agent per server, managed from a Windows desktop app.

> Status: early development (milestone 1). See [docs/ROADMAP.md](docs/ROADMAP.md).

## How it fits together

```
 Windows desktop app (Wails)
        │  HTTPS + mutual TLS, over NetBird / LAN
        ▼
 vaultforge-agent  (one per server: systemd or Windows service)
   ├─ files engine   → restic: chunk · dedupe · zstd · AES-256
   ├─ block engine   → raw disk image → qemu-img → qcow2 / vmdk / vhdx
   ├─ scheduler      → cron per job; jobs without a schedule are manual only
   └─ replicator     → local repo ──► MinIO (home) ──► R2 (off-site, locked)
```

More detail in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## Repository layout

| Path | What it is |
|---|---|
| `cmd/vaultforge-agent` | The agent binary (service + CLI) |
| `internal/config` | `vaultforge.yaml` loading and validation |
| `internal/engine/files` | File snapshots (restic) |
| `internal/engine/block` | Block-level disk images, LVM/fsfreeze (Linux), VSS (Windows, planned) |
| `internal/storage` | Local → S3 replication (MinIO, R2, …) |
| `internal/vmexport` | qemu-img conversion, OVF for VMware, Proxmox API push |
| `internal/jobs` | Runs a job end to end and keeps history |
| `internal/scheduler` | Cron scheduling |
| `internal/api` | Management API used by the desktop app |
| `desktop/` | Windows desktop app (Wails + vanilla JS) |
| `packaging/` | Example config, systemd unit |

## Quick start (agent, Linux)

```bash
# 1. Prerequisites
sudo apt install restic qemu-utils

# 2. Build (or grab a CI artifact)
make agent && sudo install bin/vaultforge-agent /usr/local/bin/

# 3. Configure
sudo mkdir -p /etc/vaultforge
sudo cp packaging/vaultforge.example.yaml /etc/vaultforge/vaultforge.yaml
sudo chmod 600 /etc/vaultforge/vaultforge.yaml
head -c 32 /dev/urandom | base64 | sudo tee /etc/vaultforge/restic-password >/dev/null
sudo chmod 600 /etc/vaultforge/restic-password
#    → edit the yaml: server name, targets, jobs. Save the restic password in your password manager!

# 4. Try a job by hand, then install the service
sudo vaultforge-agent backup nightly-files
sudo vaultforge-agent install && sudo vaultforge-agent start
```

On Windows, run the same commands from an Administrator prompt using `vaultforge-agent-windows-amd64.exe`. The config goes in `C:\ProgramData\VaultForge\vaultforge.yaml`.

## Desktop app

```bash
go install github.com/wailsapp/wails/v2/cmd/wails@latest
make desktop-dev     # live reload
make desktop         # builds desktop/build/bin/VaultForge.exe
```

Opened in a normal browser (`cd desktop/frontend && npm run dev`), the UI shows sample data.

## Development

```bash
make test     # go vet + unit tests
make agents   # cross-compile Linux amd64/arm64 + Windows
```

## Security notes

- Backups are encrypted **before** they leave the server. S3 targets only ever see ciphertext.
- **Lose the restic password and the backups are gone.** Keep it somewhere other than the server.
- The agent API requires mutual TLS. Bind it to a NetBird or LAN address, never a public interface.
- Give agents S3 keys that **cannot delete**, and turn on bucket lock (R2) or object lock (MinIO) for ransomware protection.

## Checking a config

Before restarting the service after editing `vaultforge.yaml`, run:

```bash
sudo vaultforge-agent check
```

It checks the YAML, restic, the encryption key file, the folders, the certificates, every job's schedule and every S3 target, without changing anything.
