import { esc } from '../core.js';

// Filled in by the one-click restore work.
export async function render(arg) {
  return `<div class="head"><div><h1>Restore${arg ? ' ' + esc(arg) : ''}</h1><p class="sub">One-click restore is coming in the next update.</p></div></div>`;
}

export function mount() {}
