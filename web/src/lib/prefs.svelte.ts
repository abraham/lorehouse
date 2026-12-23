import { request } from './api';
import { Remote } from './remote.svelte';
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
/** Getting the synced preferences; without them this device's are used. */
export const prefsLoad = new Remote<Partial<Preferences>>();
/** Sending the last change to the server. This device has it either way. */
export const prefsSync = new Remote<Preferences>();

export function applyPrefs() {
  const root = document.documentElement;
  if (prefs.theme === 'system') delete root.dataset.theme;
  else root.dataset.theme = prefs.theme;
  root.style.setProperty('--reader-size', `${prefs.font_size}px`);
  root.style.setProperty('--reader-width', { narrow: '36rem', normal: '46rem', wide: '62rem' }[prefs.width]);
}

export async function loadServerPrefs() {
  if (!session.data) return;
  const loaded = await prefsLoad.run(async (signal) =>
    validPrefs(await request<unknown>('/api/me/preferences', { cache: 'no-store', signal })),
  );
  if (!loaded) return;
  Object.assign(prefs, prefsLoad.data);
  localStorage.setItem(key, JSON.stringify(prefs));
}

export async function savePrefs(patch: Partial<Preferences>) {
  Object.assign(prefs, patch);
  localStorage.setItem(key, JSON.stringify(prefs));
  if (!session.data) return;
  const sent = { ...prefs };
  await prefsSync.run(async () => {
    await send('PUT', '/api/me/preferences', sent);
    return sent;
  });
}
