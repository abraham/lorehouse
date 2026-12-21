import { request } from './api';
import { send, session } from './session.svelte';
import type { Preferences } from './types';

const key = 'lorehouse.prefs';
const defaults: Preferences = { theme: 'system', font_size: 18, width: 'normal', default_collection: '' };

/** The fields of a stored or synced document that are valid preferences;
 * the rest (an older version's, or edited by hand) are dropped. */
export function validPrefs(value: unknown): Partial<Preferences> {
  if (typeof value !== 'object' || value === null) return {};
  const v = value as Record<string, unknown>;
  const out: Partial<Preferences> = {};
  if (v.theme === 'system' || v.theme === 'light' || v.theme === 'dark') out.theme = v.theme;
  if (typeof v.font_size === 'number' && v.font_size >= 14 && v.font_size <= 24)
    out.font_size = Math.round(v.font_size);
  if (v.width === 'narrow' || v.width === 'normal' || v.width === 'wide') out.width = v.width;
  if (typeof v.default_collection === 'string') out.default_collection = v.default_collection;
  return out;
}

/** The preferences kept on this device, over the defaults. */
export function storedPrefs(): Preferences {
  try {
    return { ...defaults, ...validPrefs(JSON.parse(localStorage.getItem(key) ?? '{}')) };
  } catch {
    return { ...defaults };
  }
}

// Kept in localStorage for everyone, and synced across devices when signed in.
export const prefs = $state<Preferences>(storedPrefs());
/** Why the last change didn't reach the server, if it didn't. */
export const prefsSync = $state({ error: '' });

export function applyPrefs() {
  const root = document.documentElement;
  if (prefs.theme === 'system') delete root.dataset.theme;
  else root.dataset.theme = prefs.theme;
  root.style.setProperty('--reader-size', `${prefs.font_size}px`);
  root.style.setProperty('--reader-width', { narrow: '36rem', normal: '46rem', wide: '62rem' }[prefs.width]);
}

export async function loadServerPrefs() {
  if (session.status !== 'signed-in') return;
  try {
    Object.assign(prefs, validPrefs(await request<unknown>('/api/me/preferences', { cache: 'no-store' })));
    localStorage.setItem(key, JSON.stringify(prefs));
  } catch {
    // keep the local ones
  }
}

export async function savePrefs(patch: Partial<Preferences>) {
  Object.assign(prefs, patch);
  localStorage.setItem(key, JSON.stringify(prefs));
  if (session.status !== 'signed-in') return;
  try {
    await send('PUT', '/api/me/preferences', { ...prefs });
    prefsSync.error = '';
  } catch (err) {
    prefsSync.error = err instanceof Error ? err.message : String(err);
  }
}
