# Disaster recovery

## When a server is gone

1. Order a new VPS with the **same Ubuntu version** as the lost server.
2. In the app: **Disaster recovery**. Pick the server, enter the new VPS's IP and root password, then confirm its fingerprint.
3. VaultForge then:
   1. removes the old NetBird peer and joins the new machine **under the same name**
   2. installs the agent with the lost server's config and encryption key (from the app's vault, or the key you paste)
   3. restores the newest backup **straight from S3** over the fresh system
   4. reboots, then runs a backup, which first downloads the backup history from S3 so the repository continues where it left off

The restore deliberately leaves these alone, because they belong to the new machine:

- boot files and kernel modules: `/boot`, `/lib/modules`
- disks: `/etc/fstab`, `/etc/crypttab`
- network: `/etc/netplan`, `/etc/hosts`, `/etc/hostname`, `/etc/resolv.conf`
- cloud-init and the machine ID
- NetBird's new identity
- VaultForge's own files

Everything else comes back: `/etc`, `/home`, `/root`, `/opt`, `/srv`, `/var` (including Docker volumes and database files), `/usr` and the package database.

## Weekly disk images

The **Recommended** plan streams a bootable image of the system disk to the first S3 target every Sunday, as `<server>-weekly-image-<time>.img.zst`. It never touches the local disk, so servers without room for a full image are fine.

The image is **crash-consistent**: a copy of a running disk, like pulling the plug. Use it to:
- create a VM: **Restore → As a new VM**, on Proxmox or as a VMware `.ova`
- inspect old disks

For data, the file backups are what count. A rebuild uses those.

## If the local repository is lost but S3 is fine

Before its next backup, the agent notices the missing repository and downloads it from S3 first. A new, unrelated repository is never mixed into the copies in the bucket.

## Without the app

On any Linux machine with restic and access to the bucket:

```bash
export AWS_ACCESS_KEY_ID=… AWS_SECRET_ACCESS_KEY=… AWS_DEFAULT_REGION=us-east-1
restic -r s3:http://<rustfs-ip>:9000/vaultforge/<server>/files snapshots
restic -r s3:http://<rustfs-ip>:9000/vaultforge/<server>/files restore latest -t /restore
```

The repository password is the server's encryption key (in your password manager, and in the key bundle).

## Recovery ISO

Every release includes `vaultforge-recovery-amd64.iso`, a Debian live system (BIOS, UEFI and Secure Boot) with:
- restic and the VaultForge agent
- NetBird
- disk tools: parted, growpart, LVM, ext4/xfs/btrfs
- drivers for VirtIO, VMware and Hyper-V, plus firmware for common physical hardware

The base ISO holds no secrets. The desktop app makes your own copy (**Settings → Recovery ISO**) by writing your recovery config into a 1 MiB slot reserved inside the ISO. The config is encrypted with your master passphrase, and holds:
- the S3 targets
- every server's encryption key
- a reusable, *ephemeral* NetBird setup key for the `recovery` group
- a certificate for the app connection

**When it boots:**
1. Type the master passphrase on the console. After 5 wrong tries, the keys stay locked until a reboot.
2. The console joins NetBird as `recovery-xxxx` and waits for the app.
3. In **Disaster recovery**, pick the server and the disk. The console then:
   1. writes the newest weekly image onto the disk
   2. grows the system partition (plain partitions or LVM)
   3. lays the newest file backup on top
   4. switches a static network config to DHCP
   5. drops the stale local repository, so the next backup downloads the full history from S3
4. Detach the ISO and start the machine. It comes back under its own name in NetBird.

A shell is on Ctrl+Alt+F2. Every pull request that touches the ISO boots it in QEMU (BIOS and UEFI) before it can merge.
