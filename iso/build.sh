#!/bin/bash
# Builds the VaultForge recovery ISO. Runs inside a privileged Debian container:
#   docker run --rm --privileged -v "$PWD":/src -w /src/iso debian:trixie ./build.sh VERSION AGENT_BINARY
set -euo pipefail
VERSION=${1:?version}
AGENT=${2:?path to vaultforge-agent-linux-amd64}

apt-get update -qq
apt-get install -y -qq live-build debootstrap xorriso squashfs-tools grub-efi-amd64-bin grub-pc-bin \
  mtools dosfstools isolinux syslinux-common shim-signed grub-efi-amd64-signed >/dev/null

work=$(mktemp -d)
cp -r config "$work/config-src"
cd "$work"
lb config \
  --distribution trixie \
  --archive-areas "main contrib non-free-firmware" \
  --debian-installer none \
  --binary-images iso-hybrid \
  --bootloaders "grub-efi syslinux" \
  --uefi-secure-boot enable \
  --firmware-binary true --firmware-chroot true \
  --apt-recommends false \
  --memtest none \
  --iso-volume "VAULTFORGE_RECOVERY" \
  --iso-application "VaultForge Recovery" \
  --iso-publisher "VaultForge" \
  --bootappend-live "boot=live components quiet console=tty0 console=ttyS0,115200n8 hostname=vaultforge-recovery live-config.noautologin"
cp -r config-src/* config/

# The agent, and the empty 1 MiB recovery slot the desktop app fills in.
install -D -m 755 "$AGENT" config/includes.chroot/usr/local/bin/vaultforge-agent
mkdir -p config/includes.binary/vaultforge
"$AGENT" emit-empty-slot > config/includes.binary/vaultforge/recovery.slot

# Boot straight into recovery after 3 seconds (default menus wait for a key).
mkdir -p config/bootloaders
cp -r /usr/share/live/build/bootloaders/. config/bootloaders/
ls config/bootloaders
{ grep -rlE 'set timeout|^[[:space:]]*timeout ' config/bootloaders || true; } | while read -r f; do
  sed -i -E 's/set timeout=[0-9]+/set timeout=3/; s/^([[:space:]]*)timeout [0-9]+/\1timeout 30/' "$f"
  echo "boot menu timeout set in $f"
done
# GRUB (UEFI boot) ships with no timeout, so it would wait at the menu forever.
g=config/bootloaders/grub-pc/grub.cfg
if [ -f "$g" ]; then
  printf '\nset default=0\nset timeout=3\n' >> "$g"
  echo "boot menu timeout set in $g"
fi
# Show the BIOS boot menu on the serial port too (for automated boot tests).
for f in config/bootloaders/isolinux/isolinux.cfg config/bootloaders/syslinux/syslinux.cfg; do
  [ -f "$f" ] && sed -i '1i serial 0 115200' "$f"
done
grep -rn "timeout" config/bootloaders/isolinux config/bootloaders/grub-pc 2>/dev/null | head -20 || true

lb build
iso=$(ls -1 *.iso | head -n1)
mkdir -p /src/dist
cp "$iso" /src/dist/vaultforge-recovery-amd64.iso
echo "built VaultForge recovery ISO ${VERSION}: $(du -h "$iso" | cut -f1)"
ls -la /src/dist
