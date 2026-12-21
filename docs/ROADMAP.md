# Roadmap

## Milestone 1 — Agent core ✅ (this commit)
- [x] Config file with validation and an example
- [x] File snapshots via restic, with hooks and GFS retention
- [x] Block-level disk images (skip-zero / every-sector), manual or scheduled
- [x] LVM snapshot and fsfreeze helpers (Linux)
- [x] Local repo → S3 mirroring (MinIO, R2, any S3), no-delete mode, bandwidth limit
- [x] qemu-img conversion (qcow2, vmdk, vhdx, vdi), OVF generation, Proxmox API push
- [x] Cron scheduler, job history, mTLS management API
- [x] systemd / Windows service install
- [x] CI: tests on Linux and Windows, agent builds, Windows desktop build

## Releases and updates ✅
- [x] Signed GitHub releases (Ed25519 manifest)
- [x] Agent auto-update with maintenance window, canary/stable channels, self-test and rollback
- [x] Desktop app self-update on close

## Milestone 2 — Desktop app v1
- [x] Wails shell, dashboard with live agent status, run jobs
- [ ] Certificate setup wizard (create CA, issue agent and client certs)
- [ ] Live job progress (server-sent events from the agent)
- [ ] Failure notifications (email via MailForge SMTP, ntfy, webhook)

## Milestone 3 — Configuration from the app
- [ ] Edit jobs and targets in the UI; the agent validates and reloads
- [ ] "Test connection" for S3 targets
- [ ] Store S3 secrets in the OS keychain instead of YAML

## Milestone 4 — Restore and migrate
- [ ] Snapshot browser and file restore (side-by-side, overwrite, download .zip)
- [ ] Migrate-to-VM wizard: Proxmox push, VMware OVA, post-conversion fixups
- [ ] Monthly automatic test restore into a scratch VM
- [ ] Restore from S3 when the local repo is gone

## Milestone 5 — Windows and bare metal
- [ ] VSS snapshots for block images on Windows
- [ ] `used-blocks` mode (ext4/xfs/NTFS allocation bitmaps)
- [ ] Changed-block tracking between images
- [ ] Recovery ISO (Linux) and WinPE USB for bare-metal restore
- [ ] Code signing for the Windows binaries

## One-click (December 2026) ✅
- [x] `vaultforge-agent check`, live progress in the app
- [x] Add server: SSH or one-line install, NetBird setup keys via API, the app's own CA, DPAPI vault, key bundle in S3
- [x] One-click restore: files (side, in place, zip), whole server, new VM (Proxmox push, VMware .ova), from local or S3
- [x] Disaster recovery: rebuild a lost server on a new VPS from S3
- [x] Weekly disk images streamed to S3; lost local repos re-seeded from S3

## Next
- [ ] VSS block images and the agent installer for Windows servers
- [ ] Alerts (MailForge email, ntfy, Discord)
- [ ] Clean up locked S3 objects after their retention ends
- [ ] Test restore on a schedule
