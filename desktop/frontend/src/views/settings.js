import { go, esc, toast, field, busyButton } from '../core.js';

export async function render() {
  const s = go ? await go.Setup() : { netbird_url: 'https://vpn.hardynetworks.net', netbird_group: 'servers', has_token: true, has_passphrase: false, targets: [{ name: 'rustfs', endpoint: '100.71.103.57:9000', bucket: 'vaultforge', region: 'us-east-1', access_key: 'vaultforge-game', no_delete: true }], missing: ['a master passphrase'] };
  const px = go ? await go.GetProxmox() : {};
  const iso = go ? await go.RecoveryISOInfo() : { servers: ['mail-vps'], missing_keys: ['game-vps'], targets: ['rustfs'], release: 'v0.2.0' };
  const targets = (s.targets ?? []).map((t) => `<tr><td>${esc(t.name)}</td><td class="mono">${esc(t.endpoint)}/${esc(t.bucket)}</td><td>${t.no_delete ? 'locked bucket' : ''}</td></tr>`).join('');
  return `<div class="head"><div><h1>Settings</h1><p class="sub">Everything secret here is encrypted for your Windows user (DPAPI) and never written to settings.json.</p></div></div>
  ${s.missing?.length ? `<div class="notice warn">Needed before adding servers: ${esc(s.missing.join(', '))}.</div>` : '<div class="notice good">Setup is complete. You can add servers with one click.</div>'}

  <section class="card"><h2>NetBird</h2>
    <p class="muted" style="margin:0">VaultForge creates a one-time setup key for each new server. Create a personal access token in NetBird under <b>Team → Users → your user → Create token</b>.</p>
    <div class="grid two">
      ${field('Management address', `id="nb-url" value="${esc(s.netbird_url || '')}" placeholder="https://vpn.example.net"`)}
      ${field('Group for new servers', `id="nb-group" value="${esc(s.netbird_group || 'servers')}"`)}
      ${field(s.has_token ? 'Access token (saved; leave empty to keep)' : 'Access token', 'id="nb-token" type="password" autocomplete="off"')}
    </div>
    <div class="row"><button id="nb-save">Save and test</button></div>
  </section>

  <section class="card"><h2>Storage targets</h2>
    <table><thead><tr><th>Name</th><th>Bucket</th><th></th></tr></thead><tbody>${targets || '<tr><td colspan="3" class="muted">None yet.</td></tr>'}</tbody></table>
    <details ${targets ? '' : 'open'}><summary>Add or change a target</summary>
      <div class="grid two" style="margin-top:12px">
        ${field('Name', 'id="t-name" value="rustfs"')}
        ${field('Endpoint (host:port, NetBird IP)', 'id="t-endpoint" placeholder="100.71.103.57:9000"')}
        ${field('Bucket', 'id="t-bucket" value="vaultforge"')}
        ${field('Region', 'id="t-region" value="us-east-1"')}
        ${field('Access key', 'id="t-access" autocomplete="off"')}
        ${field('Secret key', 'id="t-secret" type="password" autocomplete="off"')}
      </div>
      <label class="check"><input type="checkbox" id="t-ssl">Use HTTPS (not needed over NetBird)</label>
      <label class="check"><input type="checkbox" id="t-nodelete" checked>Bucket has object lock: never delete old files</label>
      <div class="row"><button id="t-save">Test and save</button></div>
    </details>
  </section>

  <section class="card"><h2>Proxmox (for "restore as a new VM")</h2>
    <p class="muted" style="margin:0">Create an API token in Proxmox (Datacenter → Permissions → API Tokens) with a role allowing VM.Allocate, VM.Config.*, Datastore.AllocateSpace and Datastore.AllocateTemplate. Proxmox VE 8.2 or newer is needed for disk import.</p>
    <div class="grid two">
      ${field('Address', `id="px-url" value="${esc(px.base_url || '')}" placeholder="https://pve.lan:8006"`)}
      ${field('Node', `id="px-node" value="${esc(px.node || 'pve')}"`)}
      ${field('Token ID', `id="px-tid" value="${esc(px.token_id || '')}" placeholder="vaultforge@pve!restore"`)}
      ${field(px.has_secret ? 'Token secret (saved; leave empty to keep)' : 'Token secret', 'id="px-secret" type="password" autocomplete="off"')}
      ${field('Import storage (allows "import")', `id="px-imp" value="${esc(px.import_storage || 'local')}"`)}
      ${field('Disk storage', `id="px-disk" value="${esc(px.disk_storage || 'local-lvm')}"`)}
      ${field('Network bridge', `id="px-br" value="${esc(px.bridge || 'vmbr0')}"`)}
    </div>
    <label class="check"><input type="checkbox" id="px-insecure" ${px.insecure_tls ? 'checked' : ''}>Accept Proxmox's self-signed certificate</label>
    <div class="row"><button id="px-save">Save</button></div>
  </section>

  <section class="card"><h2>Master passphrase</h2>
    <p class="muted" style="margin:0">Encrypts the key bundle stored in every bucket: each server's encryption key, its config and this app's certificate authority. With this passphrase and bucket access, a new PC can restore everything. <b>Store it in your password manager. It cannot be recovered.</b></p>
    <div class="grid two">
      ${field(s.has_passphrase ? 'New passphrase (one is saved)' : 'Passphrase (12+ characters)', 'id="mp1" type="password" autocomplete="new-password"')}
      ${field('Repeat', 'id="mp2" type="password" autocomplete="new-password"')}
    </div>
    <div class="row"><button id="mp-save">Save and upload key bundle</button></div>
  </section>

  <section class="card"><h2>Recovery ISO</h2>
    <p class="muted" style="margin:0">One file that boots any VM, VPS or USB stick into VaultForge recovery: BIOS, UEFI and Secure Boot. Everything inside is encrypted with your master passphrase, which you type on the console when it boots. Make a fresh one after adding servers.</p>
    ${iso.missing_keys?.length ? `<div class="notice warn">The app has no encryption key for ${esc(iso.missing_keys.join(', '))}, so the ISO can't restore ${iso.missing_keys.length === 1 ? 'it' : 'them'}. Add the key below.</div>` : ''}
    <div class="kv"><span class="muted">Servers it can restore</span><span>${esc((iso.servers || []).join(', ') || 'none yet')}</span></div>
    <div class="kv"><span class="muted">Backups from</span><span>${esc((iso.targets || []).join(', ') || 'no target')}</span></div>
    <div class="kv"><span class="muted">Base system</span><span>${iso.release ? 'Debian live ' + esc(iso.release) + ' · about 600 MB · signature checked' : 'needs a published release'}</span></div>
    <div class="kv"><span class="muted">NetBird</span><span>reusable ephemeral key · group "recovery" · valid 1 year</span></div>
    ${field('Master passphrase (to confirm)', 'id="iso-pass" type="password" autocomplete="off"')}
    <div class="row"><button class="primary" id="iso-go">Create recovery ISO</button></div>
    <div id="iso-prog"></div>
    <details><summary>Booting it</summary><div class="muted" style="font-size:13px;line-height:1.6;margin-top:8px">
      <b>Proxmox / KVM:</b> upload to ISO storage; new VM with a disk at least as big as the server's; boot from the CD.<br>
      <b>VMware / Hyper-V:</b> attach as a CD/DVD. Secure Boot can stay on (Hyper-V Gen 2: Microsoft UEFI CA template).<br>
      <b>VPS provider:</b> use its custom ISO / mount ISO option, then reboot into it.<br>
      <b>Physical machine:</b> write to USB with Rufus (DD mode) or balenaEtcher.<br>
      Match the firmware (BIOS or UEFI) of the original server; the restore tells you which.</div></details>
  </section>

  <section class="card"><h2>Encryption key for a server set up by hand</h2>
    <p class="muted" style="margin:0">Servers added with the Add server page are already covered. For one you installed by hand (like game-vps), paste its key from your password manager so the key bundle and recovery ISO can restore it.</p>
    <div class="grid two">
      ${field('Server name', `id="k-name" value="${esc(iso.missing_keys?.[0] || '')}"`)}
      ${field('Encryption key', 'id="k-key" type="password" autocomplete="off"')}
    </div>
    <div class="row"><button id="k-save">Save key</button></div>
  </section>

  <section class="card"><h2>New PC? Recover from a bucket</h2>
    <p class="muted" style="margin:0">Add the storage target above first, then enter the master passphrase.</p>
    <div class="grid two">
      ${field('Target name', 'id="r-target" value="rustfs"')}
      ${field('Master passphrase', 'id="r-pass" type="password" autocomplete="off"')}
    </div>
    <div class="row"><button id="r-go">Recover keys</button></div>
  </section>`;
}

export function mount(el, rerender) {
  const v = (id) => el.querySelector(`#${id}`)?.value.trim() ?? '';
  const ok = (m) => toast(m, 'good');
  el.querySelector('#nb-save').addEventListener('click', (e) => busyButton(e.target, 'Testing…', async () => {
    if (go) await go.SaveNetBird(v('nb-url'), v('nb-group'), el.querySelector('#nb-token').value);
    ok('NetBird saved.'); rerender();
  }));
  el.querySelector('#t-save').addEventListener('click', (e) => busyButton(e.target, 'Testing…', async () => {
    if (go) await go.SaveTarget({ name: v('t-name'), endpoint: v('t-endpoint'), bucket: v('t-bucket'), region: v('t-region'), access_key: v('t-access'), secret_key: el.querySelector('#t-secret').value, use_ssl: el.querySelector('#t-ssl').checked, no_delete: el.querySelector('#t-nodelete').checked });
    ok('Target reachable and saved.'); rerender();
  }));
  el.querySelector('#px-save').addEventListener('click', (e) => busyButton(e.target, 'Saving…', async () => {
    if (go) await go.SaveProxmox({ base_url: v('px-url'), token_id: v('px-tid'), node: v('px-node'), import_storage: v('px-imp'), disk_storage: v('px-disk'), bridge: v('px-br'), insecure_tls: el.querySelector('#px-insecure').checked }, el.querySelector('#px-secret').value);
    ok('Proxmox saved.'); rerender();
  }));
  el.querySelector('#k-save').addEventListener('click', (e) => busyButton(e.target, 'Saving…', async () => {
    if (go) await go.SaveServerKey(v('k-name'), el.querySelector('#k-key').value);
    ok('Key saved and key bundle updated.'); rerender();
  }));
  el.querySelector('#iso-go').addEventListener('click', (e) => busyButton(e.target, 'Starting…', async () => {
    if (go) await go.CreateRecoveryISO(el.querySelector('#iso-pass').value);
    else window.dispatchEvent(new CustomEvent('vf-iso', { detail: { label: 'Downloading the base ISO', percent: 42 } }));
  }));
  el.querySelector('#mp-save').addEventListener('click', (e) => busyButton(e.target, 'Saving…', async () => {
    const a = el.querySelector('#mp1').value;
    if (a !== el.querySelector('#mp2').value) throw new Error('The passphrases do not match');
    if (go) await go.SavePassphrase(a);
    ok('Passphrase saved and key bundle uploaded.'); rerender();
  }));
  el.querySelector('#r-go').addEventListener('click', (e) => busyButton(e.target, 'Recovering…', async () => {
    const n = go ? await go.RecoverKeys(v('r-target'), el.querySelector('#r-pass').value) : 0;
    ok(`Recovered keys for ${n} server(s).`); rerender();
  }));
}

// ISO progress events, shown wherever the Settings page is.
function showISO(e) {
  const box = document.getElementById('iso-prog');
  if (!box) return;
  if (e.error) box.innerHTML = `<div class="notice warn">${esc(e.error)}</div>`;
  else if (e.done) box.innerHTML = `<div class="notice good"><b>Saved ${esc(e.path)}</b>Boot it in a VM or write it to USB. Keep it with your other recovery notes.</div>`;
  else box.innerHTML = `<div class="ok" style="font-size:13px">${esc(e.label)}${e.percent ? ' · ' + Math.round(e.percent) + '%' : ''}</div><div class="bar"><div style="width:${Math.round(e.percent || 0)}%"></div></div>`;
}
window.runtime?.EventsOn?.('iso', showISO);
window.addEventListener('vf-iso', (e) => showISO(e.detail));
