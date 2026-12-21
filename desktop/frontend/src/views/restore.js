import { go, esc, state, toast, busyButton, loadServers } from '../core.js';

// One page, three questions with sensible defaults, one button.
const ui = { server: '', what: 'files', from: 'local', snap: 'latest', path: '/', picked: new Set(), mode: 'side', snaps: [], nodes: [], images: [], confirm: '', to: 'proxmox', vmid: '' };

const SAMPLE_SNAPS = [{ short_id: '03e40cd1', time: new Date().toISOString(), tags: ['job:nightly-files'] }, { short_id: 'd8856851', time: new Date(Date.now() - 864e5).toISOString(), tags: ['job:nightly-files'] }];
const SAMPLE_NODES = [{ name: 'etc', type: 'dir', path: '/etc' }, { name: 'home', type: 'dir', path: '/home' }, { name: 'opt', type: 'dir', path: '/opt' }, { name: 'root', type: 'dir', path: '/root' }, { name: 'var', type: 'dir', path: '/var' }];

const parse = (x) => (typeof x === 'string' ? JSON.parse(x) : x) ?? [];

async function load() {
  try {
    ui.snaps = go ? parse(await go.Snapshots(ui.server, ui.from)).reverse() : SAMPLE_SNAPS;
  } catch (e) { ui.snaps = []; toast(`Could not list restore points from ${ui.from}: ${e}`); }
  await browse(ui.path);
  try { ui.images = go ? parse(await go.Images(ui.server)) : []; } catch { ui.images = []; }
}

async function browse(path) {
  ui.path = path;
  try {
    ui.nodes = go ? parse(await go.Browse(ui.server, ui.from, ui.snap, path)) : SAMPLE_NODES;
  } catch { ui.nodes = []; }
}

function choice(group, id, label, detail, on) {
  return `<button class="choice-card${on ? ' on' : ''}" data-${group}="${esc(id)}" aria-pressed="${on}"><b>${esc(label)}</b><span class="muted">${esc(detail)}</span></button>`;
}

function task(s) {
  const t = s?.status?.tasks?.restore?.running ? s.status.tasks.restore : s?.status?.tasks?.export?.running ? s.status.tasks.export : null;
  const last = [s?.status?.tasks?.restore?.last, s?.status?.tasks?.export?.last].filter(Boolean).sort((a, b) => (b.finished > a.finished ? 1 : -1))[0];
  return { t, last };
}

export async function render(arg) {
  const online = state.servers.filter((s) => s.online);
  if (!online.length) return '<div class="head"><div><h1>Restore</h1></div></div><p class="muted">No servers online.</p>';
  const server = arg && online.find((s) => s.name === arg) ? arg : ui.server || online[0].name;
  if (server !== ui.server) { Object.assign(ui, { server, from: 'local', snap: 'latest', path: '/', picked: new Set(), confirm: '' }); await load(); }
  const s = state.servers.find((x) => x.name === server);
  const targets = s.status?.targets ?? [];
  const { t, last } = task(s);

  const snapOpts = [`<option value="latest">Latest${ui.snaps[0] ? ' · ' + new Date(ui.snaps[0].time).toLocaleString() : ''}</option>`]
    .concat(ui.snaps.map((x) => `<option value="${esc(x.short_id)}" ${ui.snap === x.short_id ? 'selected' : ''}>${new Date(x.time).toLocaleString()} · ${esc(x.short_id)}${x.tags?.includes('pre-restore') ? ' · safety backup' : ''}</option>`)).join('');

  const crumbs = ui.path.split('/').filter(Boolean);
  const tree = `<div class="browser">
      <div class="crumbs"><a href="#" data-path="/">/</a>${crumbs.map((c, i) => ` <a href="#" data-path="/${crumbs.slice(0, i + 1).map(encodeURIComponent).join('/')}">${esc(c)}</a> /`).join('')}</div>
      ${ui.nodes.map((n) => `<div class="node"><label class="check"><input type="checkbox" data-pick="${esc(n.path)}" ${ui.picked.has(n.path) ? 'checked' : ''}>${n.type === 'dir' ? `<a href="#" data-path="${esc(n.path)}">${esc(n.name)}/</a>` : esc(n.name)}</label></div>`).join('') || '<div class="muted">Empty folder</div>'}
    </div>`;

  const fromLabel = ui.from === 'local' ? 'the local copy' : ui.from;
  const when = ui.snap === 'latest' ? 'the latest backup' : `backup ${ui.snap}`;
  let summary; let cta; let body = '';
  if (ui.what === 'files') {
    const n = ui.picked.size;
    summary = `Restore ${n || 'no'} item${n === 1 ? '' : 's'} from ${fromLabel}, as of ${when}, ${ui.mode === 'side' ? 'into a separate folder' : ui.mode === 'download' ? 'as a .zip to this PC' : 'over the originals'}.`;
    cta = ui.mode === 'download' ? 'Restore and download' : `Restore ${n || ''} item${n === 1 ? '' : 's'}`;
    body = `${tree}
      <div class="row" role="radiogroup" aria-label="Where to">
        <label class="check"><input type="radio" name="mode" value="side" ${ui.mode === 'side' ? 'checked' : ''}>Next to the originals (safe)</label>
        <label class="check"><input type="radio" name="mode" value="download" ${ui.mode === 'download' ? 'checked' : ''}>Download as .zip</label>
        <label class="check"><input type="radio" name="mode" value="inplace" ${ui.mode === 'inplace' ? 'checked' : ''}>Over the originals</label>
      </div>`;
  } else if (ui.what === 'server') {
    summary = `Put the whole of ${server} back from ${fromLabel}, as of ${when}.`;
    cta = 'Restore whole server';
    body = `<div class="notice warn">This replaces the server's files with the backup. Boot files, disks, network settings, NetBird and VaultForge itself are left alone. A safety backup is taken first. Reboot afterwards.</div>
      <label class="field"><span>Type <b>${esc(server)}</b> to confirm</span><input id="confirm" value="${esc(ui.confirm)}" autocomplete="off"></label>`;
  } else {
    summary = ui.images.length ? `Create a VM from ${server}'s newest disk image (${esc(ui.images[0].name)}).` : `${server} has no disk images yet.`;
    cta = ui.to === 'proxmox' ? 'Create VM on Proxmox' : 'Build VMware .ova';
    body = ui.images.length ? `<div class="row" role="radiogroup" aria-label="Hypervisor">
        <label class="check"><input type="radio" name="to" value="proxmox" ${ui.to === 'proxmox' ? 'checked' : ''}>Proxmox (pushed and created for you)</label>
        <label class="check"><input type="radio" name="to" value="ova" ${ui.to === 'ova' ? 'checked' : ''}>VMware .ova (download)</label></div>
        ${ui.to === 'proxmox' ? `<label class="field">New VM ID<input id="vmid" type="number" value="${esc(ui.vmid || '210')}"></label>` : ''}`
      : '<div class="notice">Disk images come from an image job (the Recommended plan adds a weekly one). File backups alone cannot boot as a VM.</div>';
  }

  const running = t ? `<div class="ok" style="font-size:13px">${esc(t.progress?.phase ?? 'Working')} · ${Math.round(t.progress?.percent ?? 0)}%</div><div class="bar"><div style="width:${Math.round(t.progress?.percent ?? 0)}%"></div></div>` : '';
  const result = !t && last ? `<div class="notice ${last.status === 'succeeded' ? 'good' : 'warn'}">${esc(last.message)}
      ${/ready to download: (\S+)/.test(last.message) ? `<button id="dl" data-name="${esc(last.message.match(/ready to download: (\S+)/)[1])}">Save to this PC</button>` : ''}</div>` : '';

  return `<div class="head"><div><h1>Restore ${esc(server)}</h1><p class="sub">Everything is pre-picked for the usual case. Change only what you need.</p></div>
      ${online.length > 1 ? `<label class="field">Server<select id="server">${online.map((x) => `<option ${x.name === server ? 'selected' : ''}>${esc(x.name)}</option>`).join('')}</select></label>` : ''}</div>
    <h2 class="muted">1 · What</h2>
    <div class="grid three">
      ${choice('what', 'files', 'Files & folders', 'Pick folders or single files.', ui.what === 'files')}
      ${choice('what', 'server', 'Whole server', `Put ${server} back as it was.`, ui.what === 'server')}
      ${choice('what', 'vm', 'As a new VM', 'Proxmox or VMware, without touching the server.', ui.what === 'vm')}
    </div>
    ${ui.what !== 'vm' ? `<h2 class="muted">2 · From</h2>
    <div class="row">
      ${choice('from', 'local', 'Local copy', 'On the server · fastest', ui.from === 'local')}
      ${targets.map((n) => choice('from', n, n, 'Works even if the server is gone', ui.from === n)).join('')}
    </div>
    <label class="field">Point in time<select id="snap">${snapOpts}</select></label>` : ''}
    <section class="card">
      <div style="font-size:17px;font-weight:600">${esc(summary)}</div>
      ${body}
      ${ui.what === 'server' || (ui.what === 'files' && ui.mode === 'inplace') ? `<label class="check"><input type="checkbox" id="safety" checked>Take a safety backup of the server as it is now, first</label>
      <label class="check"><input type="checkbox" id="docker" checked>Stop Docker during the restore and start it after</label>` : ''}
      ${running}${result}
      <div class="row" style="justify-content:flex-end"><button class="primary" id="go" ${t ? 'disabled' : ''}>${esc(cta)}</button></div>
    </section>`;
}

export function mount(el, rerender) {
  const re = () => rerender();
  el.querySelector('#server')?.addEventListener('change', (e) => { location.hash = '#restore/' + encodeURIComponent(e.target.value); });
  el.querySelectorAll('[data-what]').forEach((b) => b.addEventListener('click', () => { ui.what = b.dataset.what; re(); }));
  el.querySelectorAll('[data-from]').forEach((b) => b.addEventListener('click', async () => { ui.from = b.dataset.from; ui.snap = 'latest'; ui.path = '/'; ui.picked.clear(); await load(); re(); }));
  el.querySelector('#snap')?.addEventListener('change', async (e) => { ui.snap = e.target.value; await browse(ui.path); re(); });
  el.querySelectorAll('[data-path]').forEach((a) => a.addEventListener('click', async (e) => { e.preventDefault(); await browse(decodeURIComponent(a.dataset.path)); re(); }));
  el.querySelectorAll('[data-pick]').forEach((c) => c.addEventListener('change', () => { c.checked ? ui.picked.add(c.dataset.pick) : ui.picked.delete(c.dataset.pick); re(); }));
  el.querySelectorAll('input[name=mode]').forEach((r) => r.addEventListener('change', () => { ui.mode = r.value; re(); }));
  el.querySelectorAll('input[name=to]').forEach((r) => r.addEventListener('change', () => { ui.to = r.value; re(); }));
  el.querySelector('#confirm')?.addEventListener('input', (e) => { ui.confirm = e.target.value; });
  el.querySelector('#vmid')?.addEventListener('input', (e) => { ui.vmid = e.target.value; });
  el.querySelector('#dl')?.addEventListener('click', (e) => busyButton(e.target, 'Downloading…', async () => {
    const p = go ? await go.DownloadFile(ui.server, e.target.dataset.name) : '';
    if (p) toast(`Saved to ${p}`, 'good');
  }));
  el.querySelector('#go')?.addEventListener('click', (e) => busyButton(e.target, 'Starting…', async () => {
    const safety = el.querySelector('#safety')?.checked ?? true;
    const docker = el.querySelector('#docker')?.checked ?? true;
    if (ui.what === 'files') {
      if (!ui.picked.size) throw new Error('Tick at least one file or folder');
      if (go) await go.StartRestore(ui.server, { source: ui.from, snapshot: ui.snap, kind: 'files', paths: [...ui.picked], mode: ui.mode, safety, stop_docker: docker && ui.mode === 'inplace' });
    } else if (ui.what === 'server') {
      if (ui.confirm !== ui.server) throw new Error(`Type ${ui.server} to confirm`);
      if (go) await go.StartRestore(ui.server, { source: ui.from, snapshot: ui.snap, kind: 'server', safety, stop_docker: docker, confirm: ui.confirm });
    } else {
      if (!ui.images.length) throw new Error('No disk image to export');
      if (go) await go.StartExport(ui.server, { image: 'latest', to: ui.to, vm: { vmid: Number(ui.vmid || 210), name: ui.server } });
    }
    ui.confirm = '';
    await loadServers();
    pollUntilDone(rerender);
  }));
}

// Follow the task until it finishes, then show the result.
async function pollUntilDone(rerender) {
  for (let i = 0; i < 7200; i++) {
    await new Promise((r) => setTimeout(r, 3000));
    await loadServers();
    if (!(location.hash || '').startsWith('#restore')) return;
    rerender();
    const s = state.servers.find((x) => x.name === ui.server);
    if (!task(s).t) return;
  }
}
