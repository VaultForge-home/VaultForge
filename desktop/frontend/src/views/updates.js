import { go, esc, state, toast } from '../core.js';

export async function render() {
  const app = go ? await go.AppUpdateStatus() : { current: 'v0.1.0', latest: 'v0.2.0', ready: true };
  const rows = await Promise.all(state.servers.filter((s) => s.online).map(async (s) => {
    let u = { current: '?', channel: '?' };
    try {
      u = go ? await go.AgentUpdate(s.name) : { current: 'v0.1.0', latest: 'v0.2.0', channel: 'stable', pending: 'v0.2.0 installs in 20h (stable channel waits for canary servers)' };
      if (typeof u === 'string') u = JSON.parse(u);
    } catch (e) { u.last_error = String(e); }
    const status = u.last_error ? `<span class="bad">${esc(u.last_error)}</span>`
      : u.pending ? esc(u.pending)
      : u.latest && u.latest !== u.current ? 'Update available' : '<span class="ok">Up to date</span>';
    return `<tr><td>${esc(s.name)}</td><td class="mono">${esc(u.current)}</td><td>${status}</td><td>${esc(u.channel)}</td>
      <td><button data-agent-update="${esc(s.name)}">Update now</button></td></tr>`;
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
}

export function mount(el, rerender) {
  el.querySelector('#check-app')?.addEventListener('click', async () => { if (go) await go.CheckAppUpdate(); rerender(); });
  el.querySelector('#app-restart')?.addEventListener('click', () => go?.RestartAndUpdate());
  el.querySelectorAll('[data-agent-update]').forEach((b) => b.addEventListener('click', async () => {
    b.disabled = true;
    b.textContent = 'Updating…';
    try { if (go) await go.UpdateAgentNow(b.dataset.agentUpdate); b.textContent = 'Started'; } catch (e) { b.textContent = 'Failed'; toast(String(e)); }
  }));
}
