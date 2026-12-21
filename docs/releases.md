# Releases and automatic updates

## How it works

1. Changing the `VERSION` file on `main` (for example to `v0.2.0`, normally through a pull request) runs `.github/workflows/release.yml`, which:
   - builds the agents (Linux amd64/arm64, Windows) and `VaultForge.exe`
   - writes `manifest.json` with the SHA-256 of every file
   - signs it with the `VF_SIGNING_KEY` secret (Ed25519) → `manifest.json.sig`
   - publishes a GitHub release with all of it, and creates the tag. A version containing `-` (for example `v0.3.0-beta.1`) becomes a pre-release.
2. **Agents** check every 30 minutes inside their update window (default 04:00–06:00 server time), and never while a job runs.
   - `channel: canary` installs a new release right away.
   - `channel: stable` (the default) waits 24 hours after the release, so a canary server runs it first.
   - The agent downloads its file and checks it against the **signed** manifest. It runs `vaultforge-agent selftest` with the new binary (which must start, read the config and find restic), then swaps it in and restarts.
   - The previous version is kept as `vaultforge-agent.old`. To go back, run `vaultforge-agent rollback`.
3. **The desktop app** checks at start and every 6 hours. It downloads the new `VaultForge.exe` in the background and swaps it in when you close the app (or click **Restart and update now**).

Agents and the app have the release **public key** compiled in (`internal/update/pubkey.go`), and refuse anything not signed with the matching private key.

## One-time setup

Add the private key as an Actions secret: **Settings → Secrets and variables → Actions → New repository secret**, name `VF_SIGNING_KEY`.

## Cutting a release

Edit `VERSION` (for example `v0.2.0`), open a pull request and merge it. The release appears a few minutes after the merge. A version that is already released is refused.

## Rotating the key

```bash
go run ./cmd/vfrelease keygen
```

1. Put the public half in `internal/update/pubkey.go`, and the private half in the `VF_SIGNING_KEY` secret.
2. Cut a release **signed with the old key** that contains the new public key.
3. Once every agent runs that release, releases signed with the new key are accepted.

## Manual commands on a server

```bash
vaultforge-agent update     # install the newest release now
vaultforge-agent rollback   # back to the previous version
vaultforge-agent version
```
