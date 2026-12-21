import './style.css';
import { state, loadServers } from './core.js';
import * as servers from './views/servers.js';
import * as restore from './views/restore.js';
import * as add from './views/add.js';
import * as updates from './views/updates.js';
import * as settings from './views/settings.js';
import * as recovery from './views/recovery.js';

const views = { servers, restore, recovery, add, updates, settings };

function route() {
  const [name, ...rest] = (location.hash.slice(1) || 'servers').split('/');
  return { name: views[name] ? name : 'servers', arg: decodeURIComponent(rest.join('/')) };
}

let rendering = false;
async function render() {
  if (rendering) return;
  rendering = true;
  try {
    const { name, arg } = route();
    document.querySelectorAll('.side a').forEach((a) => {
      if (a.dataset.view === name) a.setAttribute('aria-current', 'page');
      else a.removeAttribute('aria-current');
    });
    const main = document.getElementById('view');
    main.innerHTML = await views[name].render(arg);
    views[name].mount(main, render, arg);
  } finally {
    rendering = false;
  }
}

window.addEventListener('hashchange', render);
window.addEventListener('vf-rerender', render);

// Refresh every 3 s while something runs, otherwise every 30 s. Pages with
// forms are not re-rendered by the timer, so typing is never interrupted.
async function poll() {
  await loadServers();
  if (route().name === 'servers') render();
  const busy = state.servers.some((s) => s.status?.jobs?.some((j) => j.running));
  setTimeout(poll, busy ? 3000 : 30000);
}

await loadServers();
render();
setTimeout(poll, 3000);
