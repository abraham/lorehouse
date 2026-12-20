// The lazy pages the other way round from App.test.ts: a chunk is imported
// once per test file, so My library loads here and Settings fails.
import { expect, test, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import App from './App.svelte';
import { navigate } from './lib/router.svelte';
import { session } from './lib/session.svelte';
import { mockFetch } from './test/fetch';
import { meFixture } from './test/fixtures';

test('My library loads on demand', async () => {
  Object.assign(session, { status: 'signed-in', me: meFixture() });
  mockFetch({ 'GET /api/me/bookmarks': { bookmarks: [], total: 0 } });
  navigate('/me');
  const screen = await render(App);
  await expect.element(screen.getByRole('heading', { name: 'My library', level: 1 })).toBeVisible();
});

test('Settings that fail to load offer a reload', async () => {
  vi.doMock('./routes/settings/Settings.svelte', () => {
    throw new Error('chunk gone');
  });
  mockFetch();
  navigate('/settings');
  const screen = await render(App);
  await expect.element(screen.getByRole('alert')).toMatchTextContent(/^This page didn’t load/);
});
