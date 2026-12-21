import { go, esc, toast, busyButton } from '../core.js';

// Recovery consoles (booted recovery ISOs) on the Disaster recovery page.
const ui = { ip: '', server: '', source: '', disk: '', images: [], confirm: '', grow: true, dhcp: true, polling: false };

const SAMPLE = [{ name: 'recovery-7f3a', ip: '100.71.88.14', online: true, status: { mode: 'recovery', name: 'recovery-7f3a', firmware: 'uefi', servers: ['game-vps', 'mail-vps'], targets: ['rustfs'],
  disks: [{ path: '/dev/sda', size: 171798691840, model: 'QEMU HARDDISK', empty: true }, { path: '/dev/sdb', size: 34359738368, model: 'QEMU HARDDISK', empty: true }, { path: '/dev/sr0', size: 6e8, model: 'QEMU DVD-ROM', is_medium: true }] } }];
const SAMPLE_IMAGES = [{ name: 'game-vps-weekly-image-20261220-030000.img.zst', source: 'rustfs', size: 21e9, has_meta: true, meta: { disk_size: 167503724544, firmware: 'uefi' } }];

const parse = (x) => (typeof x === 'string' ? JSON.parse(x) : x);
const gb = (n) => `${Math.round(n / 2 ** 30)} GB`;

export async function load() {
  try {
    const list = go ? (await go.RecoveryConsoles()) ?? [] : SAMPLE;
    return list.map((c) => ({ ...c, status: c.status ? parse(c.status) : null }));
  } catch (e) {
    return [];
  }
}

async function loadImages() {
  try { ui.images = go ? parse(await go.ConsoleImages(ui.ip, ui.server, ui.source)) ?? [] : SAMPLE_IMAGES; } catch (e) { ui.images = []; toast(String(e)); }
}

export async function render(consoles) {
  if (!consoles.length) {
    return `<section class="card"><h2>Recovery consoles</h2><p class="muted" style="margin:0">None running. Boot your recovery ISO (Settings → Recovery ISO) in a VM, on a VPS or from USB, unlock it, and it appears here.</p></section>`;
  }
  const want = ui.next || ui.ip;
  ui.next = '';
  const c = consoles.find((x) => x.ip === want) || consoles.find((x) => x.online) || consoles[0];
  const st = c.status;
  if (c.ip !== ui.ip && st) {
    Object.assign(ui, { ip: c.ip, server: st.servers?.[0] ?? '', source: st.targets?.[0] ?? '', disk: '', confirm: '' });
    await loadImages();
  }
  const list = consoles.map((x) => `<button class="choice-card${x.ip === c.ip ? ' on' : ''}" data-console="${esc(x.ip)}"><b>${esc(x.name)}</b><span class="muted">${esc(x.ip)} · ${x.online ? `${esc(st?.firmware?.toUpperCase() ?? '')} · keys unlocked for ${x.status?.servers?.length ?? 0} servers` : esc(x.error)}</span></button>`).join('');
  if (!st) return `<section class="card"><h2>Recovery consoles</h2><div class="row">${list}</div></section>`;

  const img = ui.images[0];
  const need = img?.has_meta ? img.meta.disk_size : 0;
  const disks = (st.disks ?? []).filter((d) => !d.is_medium).map((d) => {
    const small = need && d.size < need;
    if (!ui.disk && !small) ui.disk = d.path;
    return `<label class="card check choice"><input type="radio" name="disk" value="${esc(d.path)}" ${ui.disk === d.path ? 'checked' : ''} ${small ? 'disabled' : ''}>
      <span><b>${esc(d.path)}</b> · ${gb(d.size)} · ${esc(d.model || 'disk')}${d.empty ? ' · empty' : ' · <span class="warnc">has data</span>'}${small ? ` · <span class="muted">too small (needs ${gb(need)})</span>` : ''}</span></label>`;
  }).join('');
  const r = st.restore;
  const fw = img?.has_meta && img.meta.firmware !== st.firmware
    ? `<div class="notice warn">This image comes from a ${esc(img.meta.firmware.toUpperCase())} server but the console booted with ${esc(st.firmware.toUpperCase())}. Switch the VM's firmware to ${esc(img.meta.firmware.toUpperCase())} before starting the restored server.</div>` : '';
  const steps = ['Write the disk image', 'Grow the system partition', 'Lay the newest file backup on top', 'Check network and backup settings', 'Done: detach the ISO and start the machine']
    .map((l, i) => {
      const n = i + 1;
      const s = r?.done || (r && r.step > n) ? 'done' : r && r.step === n && !r.error ? 'now' : 'todo';
      return `<li class="step ${s}"><span class="dot" aria-hidden="true">${s === 'done' ? '✓' : n}</span>${esc(l)}</li>`;
    }).join('');
  const running = r && !r.done && !r.error;
  const prog = running ? `<div class="ok" style="font-size:13px">${esc(r.label)} · ${Math.round(r.percent || 0)}%</div><div class="bar"><div style="width:${Math.round(r.percent || 0)}%"></div></div>` : '';
  const result = r?.error ? `<div class="notice warn" role="alert"><b>Restore stopped:</b> ${esc(r.error)}</div>`
    : r?.done ? `<div class="notice good" role="status"><b>${esc(ui.server)} is on the disk.</b> ${esc(r.note || '')} Detach the ISO from the VM (or remove the USB stick) and start it; it rejoins NetBird under its own name.<button id="poweroff">Power off the console now</button></div>` : '';

  return `<section class="card"><h2>Recovery consoles</h2><div class="row">${list}</div></section>
  <div class="split">
    <section class="card">
      <h2>Put a server on ${esc(c.name)}</h2>
      <div class="grid two">
        <label class="field">Server<select id="c-server">${st.servers.map((n) => `<option ${n === ui.server ? 'selected' : ''}>${esc(n)}</option>`).join('')}</select></label>
        <label class="field">Backups from<select id="c-source">${st.targets.map((n) => `<option ${n === ui.source ? 'selected' : ''}>${esc(n)}</option>`).join('')}</select></label>
      </div>
      ${img ? `<div class="kv"><span class="muted">Disk image</span><span>${esc(img.name.replace(/\.img\.zst$/, ''))} · ${gb(img.size)} compressed</span></div>
        <div class="kv"><span class="muted">Files laid on top</span><span>newest backup</span></div>`
        : `<div class="notice warn">${esc(ui.server)} has no disk image in ${esc(ui.source)} yet. Turn on its weekly disk image on the Servers page.</div>`}
      <fieldset style="border:none;margin:0;padding:0;display:flex;flex-direction:column;gap:8px"><legend class="muted" style="font-size:13px;margin-bottom:6px">Disk to write to</legend>${disks || '<span class="muted">No disks found</span>'}</fieldset>
      <label class="check"><input type="checkbox" id="c-grow" ${ui.grow ? 'checked' : ''}>Grow the system partition to fill the disk</label>
      <label class="check"><input type="checkbox" id="c-dhcp" ${ui.dhcp ? 'checked' : ''}>Switch a static network setup to DHCP (new machine, new network)</label>
      ${fw}
      <div class="notice warn">Everything on ${esc(ui.disk || 'the disk')} will be replaced.</div>
      <label class="field"><span>Type <b>${esc(ui.server)}</b> to confirm</span><input id="c-confirm" value="${esc(ui.confirm)}" autocomplete="off"></label>
      <button class="primary" id="c-go" ${!img || running ? 'disabled' : ''}>Restore ${esc(ui.server)} onto ${esc(ui.disk)}</button>
    </section>
    <section class="card"><h2>What happens</h2><ol class="steps">${steps}</ol>${prog}${result}</section>
  </div>`;
}

export function mount(el, rerender) {
  el.querySelectorAll('[data-console]').forEach((b) => b.addEventListener('click', () => { ui.ip = ''; ui.next = b.dataset.console; rerender(); }));
  el.querySelector('#c-server')?.addEventListener('change', async (e) => { ui.server = e.target.value; ui.confirm = ''; ui.disk = ''; await loadImages(); rerender(); });
  el.querySelector('#c-source')?.addEventListener('change', async (e) => { ui.source = e.target.value; await loadImages(); rerender(); });
  el.querySelectorAll('input[name=disk]').forEach((r) => r.addEventListener('change', () => { ui.disk = r.value; rerender(); }));
  el.querySelector('#c-grow')?.addEventListener('change', (e) => { ui.grow = e.target.checked; });
  el.querySelector('#c-dhcp')?.addEventListener('change', (e) => { ui.dhcp = e.target.checked; });
  el.querySelector('#c-confirm')?.addEventListener('input', (e) => { ui.confirm = e.target.value; });
  el.querySelector('#poweroff')?.addEventListener('click', async () => { try { if (go) await go.ConsolePowerOff(ui.ip); toast('Console powering off', 'good'); } catch (e) { toast(String(e)); } });
  el.querySelector('#c-go')?.addEventListener('click', (e) => busyButton(e.target, 'Starting…', async () => {
    if (ui.confirm !== ui.server) throw new Error(`Type ${ui.server} to confirm`);
    if (!ui.disk) throw new Error('Pick a disk');
    if (go) await go.ConsoleRestore(ui.ip, { server: ui.server, disk: ui.disk, source: ui.source, image: 'latest', grow: ui.grow, dhcp: ui.dhcp, confirm: ui.confirm });
    ui.confirm = '';
    follow(rerender);
  }));
}

// Re-render every 3 s while a console restore runs.
async function follow(rerender) {
  if (ui.polling) return;
  ui.polling = true;
  try {
    for (let i = 0; i < 4000; i++) {
      await new Promise((r) => setTimeout(r, 3000));
      if (!(location.hash || '').startsWith('#recovery')) return;
      rerender();
      const cs = await load();
      const r = cs.find((c) => c.ip === ui.ip)?.status?.restore;
      if (!r || r.done || r.error) { rerender(); return; }
    }
  } finally { ui.polling = false; }
}
