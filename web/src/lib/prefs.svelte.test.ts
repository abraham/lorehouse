import { expect, test } from 'vitest';
import { json, mockFetch } from '../test/fetch';
import { meFixture } from '../test/fixtures';
import {
  applyPrefs,
  loadServerPrefs,
  prefs,
  prefsLoad,
  prefsSync,
  savePrefs,
  storedPrefs,
  validPrefs,
} from './prefs.svelte';
import { session } from './session.svelte';

const stored = () => JSON.parse(localStorage.getItem('lorehouse.prefs') ?? 'null');
const signIn = () => session.set(meFixture());

test('applyPrefs sets the theme and reader variables on the page', () => {
  const root = document.documentElement;
  Object.assign(prefs, { theme: 'dark', font_size: 20, width: 'wide' });
  applyPrefs();
  expect(root.dataset.theme).toBe('dark');
  expect(root.style.getPropertyValue('--reader-size')).toBe('20px');
  expect(root.style.getPropertyValue('--reader-width')).toBe('62rem');
  prefs.theme = 'system';
  applyPrefs();
  expect(root.dataset.theme).toBeUndefined();
});

test('savePrefs keeps changes on the device when signed out', async () => {
  const f = mockFetch();
  await savePrefs({ width: 'narrow' });
  expect(prefs.width).toBe('narrow');
  expect(stored()).toMatchObject({ width: 'narrow' });
  expect(f.calls).toHaveLength(0);
});

test('savePrefs syncs when signed in, and reports a failed sync', async () => {
  signIn();
  const f = mockFetch({ 'PUT /api/me/preferences': json(null, 204) });
  await savePrefs({ font_size: 22 });
  expect(f.calls[0].body).toMatchObject({ font_size: 22, theme: 'system' });
  expect(prefsSync.status).toBe('success');

  mockFetch({ 'PUT /api/me/preferences': json({ error: 'busy' }, 503) });
  await savePrefs({ font_size: 23 });
  expect(prefsSync.error?.message).toBe('busy');
  expect(stored()).toMatchObject({ font_size: 23 });

  mockFetch({ 'PUT /api/me/preferences': json(null, 204) });
  await savePrefs({ font_size: 24 });
  expect(prefsSync.status).toBe('success');
});

test('loadServerPrefs takes the server’s and stores them', async () => {
  const f = mockFetch({
    'GET /api/me/preferences': { theme: 'light', font_size: 16, width: 'normal', default_collection: 'k' },
  });
  await loadServerPrefs();
  expect(f.calls).toHaveLength(0); // signed out: nothing to load
  signIn();
  await loadServerPrefs();
  expect(prefs).toMatchObject({ theme: 'light', default_collection: 'k' });
  expect(stored()).toMatchObject({ default_collection: 'k' });
});

test('loadServerPrefs keeps the local ones when the server fails', async () => {
  signIn();
  prefs.theme = 'dark';
  mockFetch({ 'GET /api/me/preferences': json({ error: 'down' }, 503) });
  await loadServerPrefs();
  expect(prefs.theme).toBe('dark');
  expect(prefsLoad.error?.message).toBe('down');
});

test('storedPrefs reads this device’s over the defaults', () => {
  expect(storedPrefs()).toEqual({ theme: 'system', font_size: 18, width: 'normal', default_collection: '' });
  localStorage.setItem('lorehouse.prefs', JSON.stringify({ theme: 'dark' }));
  expect(storedPrefs()).toMatchObject({ theme: 'dark', font_size: 18 });
  localStorage.setItem('lorehouse.prefs', '{not json');
  expect(storedPrefs().theme).toBe('system');
});

test('validPrefs keeps only valid fields', () => {
  expect(validPrefs({ theme: 'light', font_size: 16.4, width: 'wide', default_collection: 'k' })).toEqual({
    theme: 'light',
    font_size: 16,
    width: 'wide',
    default_collection: 'k',
  });
  expect(validPrefs({ theme: 'sepia', font_size: 99, width: 'huge', default_collection: 3, extra: 1 })).toEqual({});
  expect(validPrefs({ font_size: '18' })).toEqual({});
  expect(validPrefs(null)).toEqual({});
  expect(validPrefs('dark')).toEqual({});
});

test('storedPrefs and loadServerPrefs drop invalid fields', async () => {
  localStorage.setItem('lorehouse.prefs', JSON.stringify({ theme: 'dark', width: 'huge', font_size: 2 }));
  expect(storedPrefs()).toEqual({ theme: 'dark', font_size: 18, width: 'normal', default_collection: '' });
  localStorage.setItem('lorehouse.prefs', 'null');
  expect(storedPrefs().theme).toBe('system');
  signIn();
  mockFetch({ 'GET /api/me/preferences': { theme: 'light', width: 'huge' } });
  await loadServerPrefs();
  expect(prefs).toMatchObject({ theme: 'light', width: 'normal' });
});
