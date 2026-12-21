import './style.css';

// Go methods bound by Wails (see desktop/app.go). When the page runs in a
// normal browser (npm run dev without Wails), we fall back to sample data.
const go = window.go?.main?.App;

const SAMPLE = [
  { name: 'mail-vps', url: 'https://100.64.0.10:7420', online: true, status: { os: 'linux/amd64', jobs: [
    { id: 'nightly-files', kind: 'files', schedule: '0 2 * * *', targets: ['minio', 'r2'], last: { status: 'succeeded', message: 'snapshot 1b77e0a1: 12 new, 40 changed files', copies: ['local', 'minio', 'r2'] } },
    { id: 'weekly-image', kind: 'image', schedule: '0 3 * * 0', targets: ['r2'] },
    { id: 'manual-block', kind: 'image', schedule: '', targets: [] } ] } },
  { name: 'netbird-vps', url: 'https://100.64.0.11:7420', online: true, status: { os: 'linux/amd64', jobs: [
    { id: 'nightly-files', kind: 'files', schedule: '15 2 * * *', targets: ['r2'], last: { status: 'warning', message: 'r2: upload timed out', copies: ['local'] } } ] } },
  { name: 'office-pc', url: 'https://100.64.0.12:7420', online: false, error: 'connection refused' },
];

// Escape anything that comes from an agent before it goes into HTML.
const esc = (v) => String(v ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

let servers = [];

async function loadServers() {
  try {
    servers = go ? await go.Servers() : SAMPLE;
    servers = servers.map((s) => ({ ...s, status: typeof s.status === 'string' ? JSON.parse(s.status) : s.status }));
  } catch (e) {
    servers = [];
    console.error(e);
  }
  const online = servers.filter((s) => s.online).length;
  document.getElementById('conn').textContent = go ? `${online} of ${servers.length} agents online` : 'Preview mode: sample data';
}

async function runJob(srv, job, btn) {
  btn.disabled = true;
  btn.textContent = 'Starting…';
  try {
    if (go) await go.RunJob(srv.url, job);
    btn.textContent = 'Started';
    setTimeout(async () => { await loadServers(); render(); }, 1500);
  } catch (e) {
    btn.textContent = 'Failed';
    alertBox(`Could not start ${job} on ${srv.name}: ${e}`);
  }
}

function alertBox(msg) {
  const n = document.createElement('div');
  n.className = 'notice warn';
  n.setAttribute('role', 'alert');
  n.textContent = msg;
  document.getElementById('view').prepend(n);
}

const views = {
  dashboard() {
    const jobs = servers.flatMap((s) => (s.status?.jobs ?? []).map((j) => ({ s, j })));
    const lastRuns = jobs.filter((x) => x.j.last);
    const okRuns = lastRuns.filter((x) => x.j.last.status === 'succeeded').length;
    const rows = servers.map((s) => {
      const files = s.status?.jobs?.find((j) => j.kind === 'files');
      const run = s.status?.jobs?.find((j) => j.running);
      const prog = run ? `<div style="margin-top:6px;font-size:12px" class="ok">${esc(run.progress?.phase ?? 'Running')} · ${Math.round(run.progress?.percent ?? 0)}%</div>
        <div style="height:6px;border-radius:3px;background:var(--line);margin-top:4px"><div style="height:6px;border-radius:3px;background:var(--accent);width:${Math.min(100, Math.round(run.progress?.percent ?? 0))}%"></div></div>` : '';
      return `<tr>
        <td><div>${esc(s.name)}</div><div class="muted mono" style="font-size:12px">${esc(s.status?.os ?? s.url)}</div></td>
        <td>${s.online ? '<span class="ok"><span class="dot"></span>Online</span>' : `<span class="bad"><span class="dot off"></span>Offline</span><div class="muted" style="font-size:12px">${esc(s.error)}</div>`}</td>
        <td>${esc(files?.last?.message ?? '—')}${prog}</td>
        <td><div class="row">${(files?.last?.copies ?? []).map((c) => `<span class="chip">${esc(c)}</span>`).join('')}</div></td>
      </tr>`;
    }).join('');
    return `
      <div class="head"><div><h1>Dashboard</h1><p class="sub">Every server, every backup, both copies — local and off-site.</p></div>
        <div class="row"><button id="add">Add server</button><a class="btn" href="#jobs" style="display:inline-flex;align-items:center;text-decoration:none;border-color:#F59E0B;color:var(--warn)">Full disk backup…</a></div></div>
      <div class="grid">
        <div class="card"><div class="stat-label">Protected servers</div><div class="stat">${servers.length}</div></div>
        <div class="card"><div class="stat-label">Agents online</div><div class="stat">${servers.filter((s) => s.online).length}</div></div>
        <div class="card"><div class="stat-label">Last runs OK</div><div class="stat">${okRuns} <span class="muted" style="font-size:16px">/ ${lastRuns.length}</span></div></div>
      </div>
      <section class="card tbl" aria-labelledby="srv"><h2 id="srv" style="padding:16px 18px 0">Servers</h2>
        <table><thead><tr><th style="width:24%">Server</th><th style="width:16%">Agent</th><th>Last file backup</th><th style="width:20%">Copies</th></tr></thead><tbody>${rows || '<tr><td colspan="4" class="muted">No servers yet. Add one to get started.</td></tr>'}</tbody></table>
      </section>`;
  },

  jobs() {
    const cards = servers.filter((s) => s.online).map((s) => `
      <section class="card"><h2>${esc(s.name)}</h2>
        ${(s.status?.jobs ?? []).map((j, i) => `
          <div class="row" style="justify-content:space-between;align-items:center;border-top:1px solid var(--line);padding-top:12px">
            <div><b>${esc(j.id)}</b> <span class="chip">${j.kind === 'image' ? 'disk image' : 'files'}</span>
              <div class="muted" style="font-size:13px">${j.schedule ? 'cron ' + esc(j.schedule) : 'Manual only'} · ${esc((j.targets ?? []).join(', ') || 'local only')}</div></div>
            <button class="${j.kind === 'image' && !j.schedule ? 'warn' : ''}" data-run="${esc(s.name)}|${i}">${j.kind === 'image' && !j.schedule ? 'Run block backup now' : 'Run now'}</button>
          </div>`).join('')}
      </section>`).join('');
    return `<div class="head"><div><h1>Backup jobs</h1><p class="sub">Jobs live in each agent's vaultforge.yaml. Editing from the app comes in milestone 3.</p></div></div>
      ${cards || '<p class="muted">No agents online.</p>'}`;
  },

  restore() {
    return `<div class="head"><div><h1>Restore</h1><p class="sub">Pick a point in time, then choose how to bring it back.</p></div></div>
      <div class="row" role="group" aria-label="Restore type">
        <button aria-pressed="false" data-mode="files">Files &amp; folders</button>
        <button aria-pressed="false" data-mode="system">Full system (bare metal)</button>
        <button aria-pressed="true" data-mode="vm">Migrate to VM (Proxmox / VMware)</button>
      </div>
      <section class="card" id="restore-body"></section>`;
  },

  storage() {
    return `<div class="head"><div><h1>Storage targets</h1><p class="sub">Backups land locally first, then replicate to every S3 target.</p></div></div>
      <div class="grid">
        <section class="card"><h2>Local repository</h2><p class="muted">Each agent writes to <span class="mono">local.path</span>. Download it with WinSCP using a read-only, chrooted SFTP user (see docs/winscp.md).</p></section>
        <section class="card"><h2>MinIO / Garage</h2><p class="muted">Self-hosted S3 at home, reached over NetBird.</p></section>
        <section class="card"><h2>Cloudflare R2</h2><p class="muted">Off-site copy. Turn on bucket lock and give agents a key that cannot delete.</p></section>
      </div>`;
  },
};

views.updates = async () => {
  const app = go ? await go.AppUpdateStatus() : { current: 'v0.1.0', latest: 'v0.2.0', ready: true };
  const rows = await Promise.all(servers.filter((s) => s.online).map(async (s) => {
    let u = { current: '?', channel: '?' };
    try { u = go ? await go.AgentUpdate(s.url) : { current: 'v0.1.0', latest: 'v0.2.0', channel: 'stable', pending: 'v0.2.0 installs in 20h (stable channel waits for canary servers)' }; } catch (e) { u.last_error = String(e); }
    if (typeof u === 'string') u = JSON.parse(u);
    const status = u.last_error ? `<span class="bad">${esc(u.last_error)}</span>`
      : u.pending ? esc(u.pending)
      : u.latest && u.latest !== u.current ? 'Update available' : '<span class="ok">Up to date</span>';
    return `<tr><td>${esc(s.name)}</td><td class="mono">${esc(u.current)}</td><td>${status}</td><td>${esc(u.channel)}</td>
      <td><button data-agent-update="${esc(s.url)}">Update now</button></td></tr>`;
  }));
  return `<div class="head"><div><h1>Updates</h1><p class="sub">Signed releases from VaultForge-home/VaultForge. Agents update themselves between 04:00 and 06:00; canary servers first.</p></div>
      <button id="check-app">Check now</button></div>
    <section class="card"><h2>Desktop app</h2>
      <div class="row" style="justify-content:space-between;align-items:center">
        <div class="muted">Installed <span class="mono">${esc(app.current)}</span>${app.latest ? ` · latest <span class="mono">${esc(app.latest)}</span>` : ''}${app.error ? ` · <span class="bad">${esc(app.error)}</span>` : ''}</div>
        ${app.ready ? '<button class="primary" id="app-restart">Restart and update now</button>' : '<span class="ok">Up to date</span>'}
      </div>
      ${app.ready ? '<div class="muted" style="font-size:13px">Or just close the app; the update installs on exit.</div>' : ''}
    </section>
    <section class="card tbl"><h2 style="padding:16px 18px 0">Agents</h2>
      <table><thead><tr><th>Server</th><th>Version</th><th>Status</th><th>Channel</th><th></th></tr></thead>
      <tbody>${rows.join('') || '<tr><td colspan="5" class="muted">No agents online.</td></tr>'}</tbody></table>
    </section>`;
};

const restoreModes = {
  files: '<h2>Files &amp; folders</h2><p class="muted">Browse a snapshot and restore into a side-by-side folder (safe), the original location, or download as .zip. Wired up in milestone 4.</p>',
  system: '<h2>Bare-metal restore</h2><p class="muted">Boot the target into rescue mode or the recovery ISO, stream the disk image back, then replay the newest file snapshot.</p><div class="notice warn">This wipes the target disk.</div>',
  vm: `<h2>Migrate to a VM</h2>
    <div class="grid">
      <label class="card check" style="align-items:flex-start"><input type="radio" name="hv" checked><span><b>Proxmox VE</b><br><span class="muted">.qcow2 · VirtIO · pushed over the Proxmox API (PVE 8.2+)</span></span></label>
      <label class="card check" style="align-items:flex-start"><input type="radio" name="hv"><span><b>VMware</b><br><span class="muted">.vmdk + .ovf / .ova · PVSCSI + VMXNET3</span></span></label>
    </div>
    <div class="grid">
      <label class="field">Proxmox host<input value="pve.hardy.internal:8006"></label>
      <label class="field">Storage<input value="local-lvm"></label>
      <label class="field">New VM ID<input type="number" value="210"></label>
    </div>
    <label class="check"><input type="checkbox" checked>Switch netplan to DHCP and disable cloud-init</label>
    <label class="check"><input type="checkbox" checked>Disable cron, certbot and outbound mail in the copy</label>
    <div class="row" style="justify-content:flex-end"><button>Dry run</button><button class="primary">Create VM</button></div>`,
};

function setRestoreMode(mode) {
  document.querySelectorAll('[data-mode]').forEach((b) => b.setAttribute('aria-pressed', String(b.dataset.mode === mode)));
  document.getElementById('restore-body').innerHTML = restoreModes[mode];
}

async function render() {
  const name = (location.hash.slice(1) || 'dashboard');
  const view = views[name] ? name : 'dashboard';
  document.querySelectorAll('.side a').forEach((a) => {
    if (a.dataset.view === view) a.setAttribute('aria-current', 'page');
    else a.removeAttribute('aria-current');
  });
  const main = document.getElementById('view');
  main.innerHTML = await views[view]();

  main.querySelectorAll('[data-run]').forEach((btn) => btn.addEventListener('click', () => {
    const [srvName, idx] = btn.dataset.run.split('|');
    const srv = servers.find((s) => s.name === srvName);
    runJob(srv, srv.status.jobs[Number(idx)].id, btn);
  }));
  main.querySelectorAll('[data-mode]').forEach((b) => b.addEventListener('click', () => setRestoreMode(b.dataset.mode)));
  if (view === 'restore') setRestoreMode('vm');
  main.querySelector('#check-app')?.addEventListener('click', async () => { if (go) await go.CheckAppUpdate(); render(); });
  main.querySelector('#app-restart')?.addEventListener('click', () => go?.RestartAndUpdate());
  main.querySelectorAll('[data-agent-update]').forEach((b) => b.addEventListener('click', async () => {
    b.disabled = true; b.textContent = 'Updating…';
    try { if (go) await go.UpdateAgentNow(b.dataset.agentUpdate); b.textContent = 'Started'; } catch (e) { b.textContent = 'Failed'; alertBox(String(e)); }
  }));
  main.querySelector('#add')?.addEventListener('click', async () => {
    const n = prompt('Server name (e.g. mail-vps)');
    const u = n && prompt('Agent URL (e.g. https://100.64.0.10:7420)');
    if (n && u && go) { await go.AddServer(n, u); await loadServers(); render(); }
  });
}

window.addEventListener('hashchange', render);
await loadServers();
render();
// Refresh every 3 s while something runs, otherwise every 30 s.
async function poll() {
  await loadServers();
  const view = location.hash || '#dashboard';
  if (view === '#dashboard' || view === '#jobs') render();
  const busy = servers.some((s) => s.status?.jobs?.some((j) => j.running));
  setTimeout(poll, busy ? 3000 : 30000);
}
setTimeout(poll, 3000);
