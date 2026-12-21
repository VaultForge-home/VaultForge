import { go, events, esc, field, busyButton, toast, loadServers } from '../core.js';
import * as consoles from './consoles.js';

const STEPS = [
  'Installing NetBird, the agent and the old server\'s keys', 'Connecting to the new agent',
  'Restoring files, databases and Docker volumes', 'Rebooting into the restored system', 'Resuming backups',
];
let prog = { server: '', step: 0, error: '', done: false };
let fp = '';
let pick = '';

export async function render() {
  const cons = await consoles.load();
  const top = `<div class="head"><div><h1>Disaster recovery</h1><p class="sub">Boot the recovery ISO anywhere and unlock it, or rebuild a lost server on a fresh VPS over SSH.</p></div></div>` + await consoles.render(cons);
  return top + '<h2 style="margin-top:12px">Or rebuild on a fresh VPS over SSH</h2>' + await renderRebuild();
}

async function renderRebuild() {
  const list = go ? await go.RebuildCandidates() : [{ name: 'game-vps', online: false, has_key: false, targets: ['rustfs'] }, { name: 'mail-vps', online: true, has_key: true, targets: ['rustfs'] }];
  if (!list.length) return '<div class="head"><div><h1>Disaster recovery</h1></div></div><p class="muted">No servers yet.</p>';
  const lost = list.filter((s) => !s.online);
  const cur = list.find((s) => s.name === pick) || lost[0] || list[0];
  pick = cur.name;
  const steps = STEPS.map((l, i) => {
    const n = i + 1;
    const st = prog.server !== cur.name ? 'todo' : prog.done || prog.step > n ? 'done' : prog.step === n ? 'now' : 'todo';
    return `<li class="step ${st}"><span class="dot" aria-hidden="true">${st === 'done' ? '✓' : n}</span>${esc(l)}</li>`;
  }).join('');
  const result = prog.server !== cur.name ? '' : prog.error ? `<div class="notice warn" role="alert"><b>Rebuild stopped:</b> ${esc(prog.error)}</div>`
    : prog.done ? `<div class="notice good" role="status"><b>${esc(cur.name)} is back.</b> Backups have resumed on the new server.</div>` : '';
  return `${lost.length ? `<div class="notice warn" role="alert"><b>${lost.map((s) => esc(s.name)).join(', ')} ${lost.length === 1 ? 'is' : 'are'} unreachable.</b> The copies in S3 are safe.</div>` : ''}
  <div class="head"><div><h2 style="font-size:20px">Rebuild ${esc(cur.name)} on a new server</h2><p class="sub">Order a fresh VPS with the same Ubuntu version, enter its address and root password, and VaultForge rebuilds it from S3.</p></div>
    <label class="field">Server<select id="pick">${list.map((s) => `<option ${s.name === cur.name ? 'selected' : ''}>${esc(s.name)}${s.online ? ' (online)' : ''}</option>`).join('')}</select></label></div>
  <div class="split">
    <section class="card">
      <h2>New server</h2>
      <div class="grid two">
        ${field('Public IP or hostname', 'id="host" autocomplete="off"')}
        ${field('Root password (used once)', 'id="pw" type="password" autocomplete="off"')}
      </div>
      <label class="field">Restore from<select id="src">${cur.targets.map((t) => `<option>${esc(t)}</option>`).join('')}</select></label>
      ${cur.has_key ? '<div class="muted" style="font-size:13px">The encryption key for this server is stored in the app.</div>'
        : field("Encryption key (from your password manager; this server was set up before the app kept keys)", 'id="rkey" type="password" autocomplete="off"')}
      ${cur.online ? '<div class="notice">This server is online. Rebuild is for servers that are gone; use Restore for a running server.</div>' : ''}
      ${fp ? `<div class="notice">New server fingerprint: <span class="mono">${esc(fp)}</span></div>` : ''}
      <button class="primary" id="go" ${cur.online ? 'disabled' : ''}>${fp ? 'Fingerprint matches: rebuild' : `Rebuild ${esc(cur.name)}`}</button>
      <div class="muted" style="font-size:13px">Takes roughly 10 to 40 minutes depending on how much data the server had.</div>
    </section>
    <section class="card"><h2>What happens</h2><ol class="steps">${steps}</ol>${result}</section>
  </div>`;
}

export function mount(el, rerender) {
  consoles.mount(el, rerender);
  const v = (id) => el.querySelector(`#${id}`)?.value.trim() ?? '';
  el.querySelector('#pick')?.addEventListener('change', (e) => { pick = e.target.value.replace(' (online)', ''); fp = ''; rerender(); });
  el.querySelector('#go')?.addEventListener('click', (e) => busyButton(e.target, 'Working…', async () => {
    if (!v('host')) throw new Error('Enter the new server\'s address');
    if (!fp) { fp = go ? await go.ProbeHost(v('host')) : 'SHA256:sample'; rerender(); return; }
    prog = { server: pick, step: 1, error: '', done: false };
    if (go) await go.Rebuild({ name: pick, host: v('host'), user: 'root', password: el.querySelector('#pw').value, fingerprint: fp, source: v('src'), restic_key: v('rkey') });
    fp = '';
    rerender();
  }));
}

events?.EventsOn?.('rebuild', async (e) => {
  prog.server = e.server;
  if (e.error) prog.error = e.error;
  else if (e.done) { prog.done = true; await loadServers(); toast(`${e.server} is back`, 'good'); }
  else prog.step = e.step;
  if ((location.hash || '').startsWith('#recovery')) window.dispatchEvent(new Event('vf-rerender'));
});
