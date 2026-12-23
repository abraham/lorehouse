// Runs before every test file: resets the shared app state around each test.
import { afterEach, beforeEach, vi } from 'vitest';
import { cleanup } from 'vitest-browser-svelte';
import { library } from '../lib/collections.svelte';
import { prefs, prefsLoad, prefsSync } from '../lib/prefs.svelte';
import { announcer, sync } from '../lib/router.svelte';
import { session } from '../lib/session.svelte';

const start = location.pathname + location.search;

beforeEach(() => {
  session.reset();
  library.reset();
  Object.assign(prefs, { theme: 'system', font_size: 18, width: 'normal', default_collection: '' });
  prefsLoad.reset();
  prefsSync.reset();
  announcer.text = '';
});

afterEach(() => {
  // Unmount first (vitest-browser-svelte would only do it before the next
  // test), so no page reacts to the reset below with real requests.
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  vi.useRealTimers();
  localStorage.clear();
  history.replaceState(null, '', start);
  sync();
  delete document.documentElement.dataset.theme;
  document.documentElement.removeAttribute('style');
});
