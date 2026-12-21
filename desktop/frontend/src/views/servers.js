import { go, esc, state, ago, toast, loadServers } from '../core.js';

// One card per server with one-click "Back up now" and "Restore".
function card(s) {
  const jobs = s.status?.jobs ?? [];
  const files = jobs.find((j) => j.kind === 'files');
  const run = jobs.find((j) => j.running);
  const last = files?.last;
  const copies = new Set(last?.copies ?? []);
  const targets = files?.targets ?? [];
  const ok = last && last.status === 'succeeded';
  const statusTxt = !s.online ? 'Offline' : run ? 'Backing up' : ok ? 'Protected' : last ? 'Needs attention' : 'No backup yet';
  const statusCls = !s.online || (last && !ok) ? 'bad' : 'ok';
  const rows = [['Local', copies.has('local')], ...targets.map((t) => [t, copies.has(t)])]
    .map(([n, has]) => `<div class="kv"><span class="muted">${esc(n)}</span><span>${last ? `${ago(last.finished)} ${has ? '✓' : '<span class="bad">✗</span>'}` : '—'}</span></div>`).join('');
  const img = jobs.find((j) => j.kind === 'image' && j.schedule);
  const imgRow = !s.online ? '' : img
    ? `<div class="kv"><span class="muted">Disk image</span><span>${img.last ? `${ago(img.last.finished)} ${img.last.status === 'succeeded' ? '✓' : '<span class="bad">✗</span>'}` : 'Scheduled'}</span></div>`
    : `<div class="kv"><span class="muted">Disk image</span><span class="warnc">None</span></div>
       <div class="notice warn" style="font-size:13px">No disk image yet, so the recovery ISO can't rebuild this server on an empty disk.
       <button data-image="${esc(s.name)}">Enable weekly disk image</button></div>`;
  const prog = run ? `<div class="ok" style="font-size:12px">${esc(run.progress?.phase ?? 'Running')} · ${Math.round(run.progress?.percent ?? 0)}%</div>
    <div class="bar"><div style="width:${Math.min(100, Math.round(run.progress?.percent ?? 0))}%"></div></div>` : '';
  return `<section class="card" aria-label="${esc(s.name)}">
    <div class="kv" style="align-items:flex-start"><div><h2>${esc(s.name)}</h2><div class="muted mono" style="font-size:12px">${esc(s.status?.os ?? s.url)}</div></div>
      <span class="${statusCls}" style="font-size:12px">${statusTxt}</span></div>
    ${s.online ? rows : `<div class="muted" style="font-size:13px">${esc(s.error)}</div>`}
    ${imgRow}
    ${prog}
    <div class="row" style="margin-top:auto">
      <button class="primary grow" data-backup="${esc(s.name)}" ${!s.online || run ? 'disabled' : ''}>${run ? 'Backing up…' : 'Back up now'}</button>
      <a class="btn grow" href="#restore/${encodeURIComponent(s.name)}">Restore…</a>
    </div>
  </section>`;
}

export async function render() {
  const list = state.servers;
  // Needs attention: offline, or the last file backup did not succeed.
  // A server busy with its first backup is not a problem yet.
  const attention = (s) => {
    if (!s.online) return true;
    const files = (s.status?.jobs ?? []).filter((j) => j.kind === 'files');
    if (files.some((j) => j.running)) return false;
    return !files.some((j) => j.last?.status === 'succeeded');
  };
  const protectedN = list.filter((s) => !attention(s)).length;
  const banner = list.length === 0 ? ''
    : protectedN === list.length
      ? `<div class="notice good" role="status"><b>All ${list.length} servers are protected.</b> Each has a recent backup.</div>`
      : `<div class="notice warn" role="status"><b>${list.length - protectedN} of ${list.length} servers need attention.</b> Check the cards marked in red.</div>`;
  return `<div class="head"><div><h1>Servers</h1><p class="sub">Each button does the whole job: snapshot, local copy, S3 copy, verify.</p></div>
      <div class="row"><a class="btn" href="#add">+ Add server</a><button class="primary" id="all">Back up everything</button></div></div>
    ${banner}
    <div class="grid cards">${list.map(card).join('') || '<p class="muted">No servers yet. <a href="#add">Add your first server</a>.</p>'}</div>`;
}

export function mount(el, rerender) {
  const start = async (name, btn) => {
    btn.disabled = true;
    btn.textContent = 'Starting…';
    try {
      if (go) await go.RunJob(name, 'nightly-files');
    } catch (e) {
      toast(`${name}: ${e}`);
    }
    setTimeout(async () => { await loadServers(); rerender(); }, 1500);
  };
  el.querySelectorAll('[data-backup]').forEach((b) => b.addEventListener('click', () => start(b.dataset.backup, b)));
  el.querySelectorAll('[data-image]').forEach((b) => b.addEventListener('click', async () => {
    const name = b.dataset.image;
    if (!confirm(`Add a weekly disk image of ${name}'s system disk, streamed to S3 every Sunday at 03:00 (about 20-30 GB upload a week for a typical server)? The first image starts right away.`)) return;
    b.disabled = true;
    b.textContent = 'Enabling…';
    try {
      const r = go ? await go.EnableImage(name) : { device: '/dev/sda', target: 'rustfs' };
      toast(`Weekly image enabled for ${r.device} → ${r.target}. The first image starts in a moment.`, 'good');
    } catch (e) { toast(`${name}: ${e}`); }
    setTimeout(async () => { await loadServers(); rerender(); }, 8000);
  }));
  el.querySelector('#all')?.addEventListener('click', (e) => {
    state.servers.filter((s) => s.online).forEach((s) => {
      const b = el.querySelector(`[data-backup="${CSS.escape(s.name)}"]`);
      if (b && !b.disabled) start(s.name, b);
    });
    e.target.disabled = true;
  });
}
