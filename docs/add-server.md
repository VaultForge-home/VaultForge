# Adding a server from the desktop app

## One-time setup (Settings page)

1. **NetBird:** your management address (for example `https://vpn.hardynetworks.net`), a group for new servers (`servers`), and a personal access token (NetBird → Team → Users → your user → Create token). The app uses the token only to create one-time setup keys (single use, expire after 1 hour) and to look up peers.
2. **Storage target:** for example RustFS at its NetBird address, with a bucket that has object lock turned on. The app tests it from your PC before saving.
3. **Master passphrase:** encrypts the key bundle (`_vaultforge/keys.age`) stored in every bucket. The bundle holds each server's backup encryption key and config, plus the app's certificate authority. **Keep the passphrase in your password manager.**

## Add server

1. Enter a name, the public IP and a root (or sudo) password or SSH key.
2. Check the fingerprint the app shows, then confirm.
3. The app then:
   1. creates a NetBird setup key
   2. issues the agent's certificate from its own CA
   3. generates the encryption key
   4. builds the config
   5. runs one script over SSH, which joins NetBird, installs restic and the signed agent release (its checksum is verified), writes the files, runs `vaultforge-agent check` and starts the service
   6. connects over NetBird, updates the key bundle and runs the first backup
4. Save the encryption key it shows you at the end.

The password is used once and never stored.

**No SSH from your PC?** Click **Get a one-line install command**. It is a single `echo … | base64 -d | sudo bash` line. It's safe to paste, because it contains no double dashes for a terminal to mangle. The app waits for the server to show up in NetBird and finishes the rest.

## Certificates

- The app runs its own certificate authority. Its key is kept in the vault, encrypted with DPAPI.
- Agents installed by the app get a certificate for `<name>.agents.vaultforge`. The app connects by NetBird IP and checks that name.
- **Servers you set up by hand:** if `ca.key` sits next to the CA file in `settings.json`, the app adopts that CA on first start, so those servers keep working with no changes.

## New PC

1. Install the app and add the same storage target in Settings.
2. Under **New PC? Recover from a bucket**, enter the master passphrase.
3. Re-add your servers. Their keys are already recovered.
