import { go, events, esc, toast, field, busyButton, loadServers } from '../core.js';

const STEPS = [
  'Joining NetBird', 'Installing restic and qemu-utils', 'Installing the agent',
  'Writing certificates and the encryption key', 'Writing the backup plan', 'Starting the service',
  'Connecting to the agent', 'Saving the encryption key to the key bundle', 'Running the first backup',
];

let progress = { step: -1, error: '', done: false, key: '', server: '' };
let fp = '';
let oneLiner = '';

export async function render() {
  const setup = go ? await go.Setup() : { ready: true, missing: [] };
  if (!setup.ready) {
    return `<div class="head"><div><h1>Add a server</h1></div></div>
      <div class="notice warn">Finish setup first: ${esc(setup.missing.join(', '))}. <a href="#settings">Open Settings</a></div>`;
  }
  const steps = STEPS.map((label, i) => {
    const n = i + 1;
    const st = progress.done || progress.step > n ? 'done' : progress.step === n ? 'now' : 'todo';
    return `<li class="step ${st}"><span class="dot" aria-hidden="true">${st === 'done' ? '✓' : n}</span>${esc(label)}</li>`;
  }).join('');
  const result = progress.error
    ? `<div class="notice warn" role="alert"><b>Install stopped:</b> ${esc(progress.error)}</div>`
    : progress.done
      ? `<div class="notice good" role="status"><b>${esc(progress.server)} is protected.</b></div>
         <div class="notice warn"><b>Save this encryption key in your password manager now.</b> It is also in the app and in the encrypted key bundle, but this is your copy if both are lost.<div class="mono keybox">${esc(progress.key)}</div>
         <button id="copy-key">Copy key</button></div>`
      : '';
  return `<div class="head"><div><h1>Add a server</h1><p class="sub">Give VaultForge one way in. It installs NetBird, the agent, certificates and a backup plan, then runs the first backup.</p></div></div>
  <div class="split">
    <section class="card">
      <h2>Connect</h2>
      <div class="grid two">
        ${field('Name', 'id="name" placeholder="mail-vps" autocomplete="off"')}
        ${field('Public IP or hostname', 'id="host" placeholder="203.0.113.24" autocomplete="off"')}
        ${field('SSH user', 'id="user" value="root"')}
        ${field('Password (used once, never stored)', 'id="pw" type="password" autocomplete="off"')}
      </div>
      <details><summary class="muted">Use an SSH key instead</summary><label class="field">Private key<textarea id="key" rows="4" class="mono"></textarea></label></details>
      <h2>Backup plan</h2>
      <div class="grid two" role="radiogroup" aria-label="Backup plan">
        <label class="card check choice"><input type="radio" name="plan" value="recommended" checked><span><b>Recommended</b><br><span class="muted">Nightly files to local + S3 (keep 7 daily, 4 weekly, 6 monthly) · weekly bootable disk image streamed to S3</span></span></label>
        <label class="card check choice"><input type="radio" name="plan" value="files"><span><b>Files only</b><br><span class="muted">Nightly files only, no disk images</span></span></label>
      </div>
      ${fp ? `<div class="notice" id="fpbox">Server fingerprint: <span class="mono">${esc(fp)}</span><br>If you can, compare it with <span class="mono">ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub</span> on the server.</div>` : ''}
      <div class="row"><button class="primary grow" id="go">${fp ? 'Fingerprint matches: install & protect' : 'Install & protect'}</button></div>
      <p class="muted" style="font-size:13px">No SSH from this PC? <a href="#" id="one">Get a one-line install command instead</a>.</p>
      ${oneLiner ? `<div class="notice">Paste this on the server as root (one line, safe to paste):<div class="mono keybox">${esc(oneLiner)}</div><button id="copy-one">Copy command</button><div class="muted" style="font-size:12px">It contains secrets for this install only, and stops working after one use.</div></div>` : ''}
    </section>
    <section class="card">
      <h2>What happens</h2>
      <ol class="steps">${steps}</ol>
      ${result}
    </section>
  </div>`;
}

export function mount(el, rerender) {
  const val = (id) => el.querySelector(`#${id}`)?.value.trim() ?? '';
  const plan = () => el.querySelector('input[name=plan]:checked')?.value ?? 'recommended';
  const keep = () => ({ name: val('name'), host: val('host'), user: val('user') });
  const restore = (k) => { for (const [id, v] of Object.entries(k)) { const i = el.querySelector(`#${id}`); if (i && v) i.value = v; } };
  if (window.__vfAdd) restore(window.__vfAdd);

  el.querySelector('#go')?.addEventListener('click', (e) => busyButton(e.target, 'Working…', async () => {
    window.__vfAdd = keep();
    if (!val('name') || !val('host')) throw new Error('Enter a name and the server address');
    if (!fp) {
      fp = go ? await go.ProbeHost(val('host')) : 'SHA256:sample';
      rerender();
      return;
    }
    progress = { step: 0, error: '', done: false, key: '', server: val('name') };
    if (go) {
      await go.InstallServer({ name: val('name'), host: val('host'), user: val('user') || 'root', password: el.querySelector('#pw').value, key_pem: val('key'), fingerprint: fp, plan: plan() });
    }
    fp = '';
    rerender();
  }));

  el.querySelector('#one')?.addEventListener('click', async (e) => {
    e.preventDefault();
    window.__vfAdd = keep();
    if (!val('name')) return toast('Enter a name first');
    try {
      oneLiner = go ? await go.OneLineInstall(val('name'), plan()) : 'echo IyEvdXNyL2Jpbi9lbnYgYmFzaAo= | base64 -d | sudo bash';
      progress = { step: 0, error: '', done: false, key: '', server: val('name') };
      rerender();
    } catch (err) { toast(String(err)); }
  });
  el.querySelector('#copy-one')?.addEventListener('click', () => navigator.clipboard.writeText(oneLiner));
  el.querySelector('#copy-key')?.addEventListener('click', () => navigator.clipboard.writeText(progress.key));
}

// Install progress arrives as Wails events, whichever page is open.
events?.EventsOn?.('install', async (e) => {
  progress.server = e.server;
  if (e.error) progress.error = e.error;
  else if (e.done) { progress.done = true; progress.key = e.restic_key; oneLiner = ''; window.__vfAdd = null; await loadServers(); }
  else progress.step = e.step;
  if ((location.hash || '').startsWith('#add')) window.dispatchEvent(new Event('vf-rerender'));
});
