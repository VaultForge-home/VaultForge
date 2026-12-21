# Downloading backups with WinSCP

Every backup is written to the local repository (`local.path`) before it goes to S3. To pull a copy to your PC, give WinSCP a **read-only, chrooted SFTP user** that can see the backups and nothing else.

## Linux server

```bash
# group + user with no shell
sudo groupadd vfdownload
sudo useradd -M -s /usr/sbin/nologin -g vfdownload vf-download
sudo passwd -l vf-download            # key-only login
sudo mkdir -p /home/vf-download/.ssh
# paste your PC's public key:
sudo nano /home/vf-download/.ssh/authorized_keys
sudo chown -R vf-download:vfdownload /home/vf-download/.ssh && sudo chmod 700 /home/vf-download/.ssh

# chroot needs a root-owned parent directory
sudo chown root:root /var/backups && sudo chmod 755 /var/backups
sudo chgrp -R vfdownload /var/backups/vaultforge
sudo chmod -R g+rX,o-rwx /var/backups/vaultforge
```

Add this to the end of `/etc/ssh/sshd_config`, then run `sudo systemctl reload ssh`:

```
Match User vf-download
    ChrootDirectory /var/backups
    ForceCommand internal-sftp -R
    AllowTcpForwarding no
    X11Forwarding no
```

`-R` makes the SFTP session read-only: the download user cannot delete or change backups.

In WinSCP, connect with protocol **SFTP**, host = the server's NetBird address, user `vf-download` and your private key. Open `vaultforge/<server_name>/`.

## What you can open without VaultForge

- `images/*.qcow2` / `*.vmdk`: import straight into Proxmox or VMware.
- `files/`: a restic repository. Use `restic -r <folder> restore latest --target <dir>` with the repository password.

## Windows server

Install the built-in OpenSSH Server feature, create a local user with read-only NTFS permissions on the backup folder, and add this to `C:\ProgramData\ssh\sshd_config`:

```
Match User vf-download
    ChrootDirectory D:\VaultForge
    ForceCommand internal-sftp -R
```
