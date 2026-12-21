// Shared state and helpers for every page.

// Go methods bound by Wails (desktop/*.go). In a plain browser (npm run dev)
// they are missing and pages fall back to sample data.
export const go = window.go?.main?.App;
export const events = window.runtime;

export const esc = (v) => String(v ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

const SAMPLE = [
  { name: 'game-vps', url: 'https://100.71.56.18:7420', online: true, status: { server: 'game-vps', os: 'linux/amd64', targets: ['rustfs'], tasks: {}, jobs: [
    { id: 'nightly-files', kind: 'files', schedule: '0 2 * * *', targets: ['rustfs'], last: { status: 'succeeded', finished: new Date().toISOString(), message: 'snapshot 03e40cd1: 636 new, 157 changed files', copies: ['local', 'rustfs'] } }] } },
  { name: 'mail-vps', url: 'https://100.71.56.40:7420', online: true, status: { server: 'mail-vps', os: 'linux/amd64', targets: ['rustfs'], tasks: {}, jobs: [
    { id: 'nightly-files', kind: 'files', schedule: '30 2 * * *', targets: ['rustfs'], running: true, progress: { phase: 'Uploading to rustfs', percent: 64 } }] } },
];

export const state = { servers: [] };

export async function loadServers() {
  try {
    const list = go ? await go.Servers() : SAMPLE;
    state.servers = (list || []).map((s) => ({ ...s, status: typeof s.status === 'string' ? JSON.parse(s.status) : s.status }));
  } catch (e) {
    state.servers = [];
    console.error(e);
  }
  const online = state.servers.filter((s) => s.online).length;
  document.getElementById('conn').textContent = go ? `${online} of ${state.servers.length} agents online` : 'Preview mode: sample data';
}

export function toast(msg, kind = 'warn') {
  const n = document.createElement('div');
  n.className = `notice ${kind}`;
  n.setAttribute('role', 'alert');
  n.textContent = msg;
  document.getElementById('view').prepend(n);
  setTimeout(() => n.remove(), 12000);
}

export function ago(iso) {
  if (!iso) return '—';
  const d = new Date(iso);
  const mins = Math.round((Date.now() - d) / 60000);
  if (mins < 1) return 'just now';
  if (mins < 60) return `${mins} min ago`;
  const h = Math.round(mins / 60);
  if (h < 36) return `${h} h ago`;
  return d.toLocaleDateString();
}

// busyButton runs fn while showing progress text on the button.
export async function busyButton(btn, label, fn) {
  const old = btn.textContent;
  btn.disabled = true;
  btn.textContent = label;
  try {
    return await fn();
  } catch (e) {
    toast(String(e?.message ?? e));
    throw e;
  } finally {
    btn.disabled = false;
    btn.textContent = old;
  }
}

export const field = (label, attrs) => `<label class="field">${esc(label)}<input ${attrs}></label>`;
