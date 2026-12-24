import { expect, test } from 'vitest';
import { userEvent } from 'vitest/browser';
import { render } from 'vitest-browser-svelte';
import { library } from '../lib/packs.svelte';
import { prefs } from '../lib/prefs.svelte';
import { route } from '../lib/router.svelte';
import { session } from '../lib/session.svelte';
import { json, mockFetch, pending } from '../test/fetch';
import { packFixture, meFixture } from '../test/fixtures';
import Home from './Home.svelte';

const packs = [
  packFixture(),
  packFixture({
    id: 'id-sail',
    pack: 'sail_en_all',
    version: 'sail_en_all_2026-09',
    name: 'sail_en_all',
    title: 'Sail',
  }),
];

const loaded = (list = packs) => library.set(list);

test('says no packs are installed when the library is empty', async () => {
  mockFetch();
  loaded([]);
  const screen = await render(Home);
  await expect.element(screen.getByText('No packs are installed yet. Admins add packs in Settings.')).toBeVisible();
  await expect.element(screen.getByRole('button', { name: 'Random article' })).not.toBeInTheDocument();
  expect(document.title).toBe('Lorehouse');
});

test('says why the library couldn’t be loaded, and tries again', async () => {
  mockFetch({ 'GET /api/v1/packs': { packs } });
  library.fail(new Error('boom'));
  const screen = await render(Home);
  await expect.element(screen.getByRole('alert')).toHaveTextContent('Couldn’t load the library: boom Try again');
  await screen.getByRole('button', { name: 'Try again' }).click();
  await expect.element(screen.getByRole('button', { name: 'Random article' })).toBeVisible();
  await expect.element(screen.getByRole('alert')).not.toBeInTheDocument();
});

test('shows the search box while the library loads', async () => {
  const f = mockFetch();
  const screen = await render(Home);
  await expect.element(screen.getByRole('combobox', { name: 'Search', exact: true })).toHaveFocus();
  await expect.element(screen.getByText('Press / anywhere to search.')).toBeVisible();
  expect(f.calls).toHaveLength(0);
});

test('picking a pack saves it as the default', async () => {
  session.set(meFixture());
  const f = mockFetch({ 'PUT /api/me/preferences': json(null, 204) });
  loaded();
  const screen = await render(Home);
  const picker = screen.getByRole('combobox', { name: 'Search in' });
  await expect.element(picker).toHaveValue('');
  await userEvent.selectOptions(picker, 'sail_en_all');
  expect(prefs.default_pack).toBe('sail_en_all');
  await expect.poll(() => f.to('PUT', '/api/me/preferences')).toHaveLength(1);
  expect(f.to('PUT', '/api/me/preferences')[0].body).toMatchObject({ default_pack: 'sail_en_all' });
});

test('the picker shows the synced preference', async () => {
  mockFetch();
  loaded();
  prefs.default_pack = 'sail_en_all';
  const screen = await render(Home);
  await expect.element(screen.getByRole('combobox', { name: 'Search in' })).toHaveValue('sail_en_all');
});

test('signed in, Home shows no history and asks for none', async () => {
  session.set(meFixture());
  const f = mockFetch();
  loaded();
  const screen = await render(Home);
  await expect.element(screen.getByRole('button', { name: 'Random article' })).toBeEnabled();
  expect(screen.getByRole('heading', { name: 'Recently viewed' }).elements()).toHaveLength(0);
  expect(f.to('GET', '/api/me/history')).toHaveLength(0);
});

test('Random article opens one from the default pack', async () => {
  const f = mockFetch({
    'GET /api/v1/random': { pack: 'sail_en_all', title: 'Reef', path: 'Reef', url: '/wiki/sail_en_all/Reef' },
  });
  loaded();
  prefs.default_pack = 'sail_en_all';
  const screen = await render(Home);
  await screen.getByRole('button', { name: 'Random article' }).click();
  await expect.poll(() => route.path).toBe('/wiki/sail_en_all/Reef');
  expect(f.calls[0].url).toBe('/api/v1/random?pack=sail_en_all');
});

test('Random article picks from every pack without a default, and waits for the answer', async () => {
  const f = mockFetch({ 'GET /api/v1/random': pending });
  loaded();
  const screen = await render(Home);
  const button = screen.getByRole('button', { name: 'Random article' });
  await button.click();
  await expect.element(button).toBeDisabled();
  expect(f.calls[0].url).toBe('/api/v1/random');
});

test('a failed Random article says why, and clears on the next try', async () => {
  const f = mockFetch({ 'GET /api/v1/random': json({ error: 'no packs' }, 503) });
  loaded();
  const screen = await render(Home);
  const button = screen.getByRole('button', { name: 'Random article' });
  await button.click();
  await expect.element(screen.getByRole('alert')).toHaveTextContent('Couldn’t open a random article: no packs');
  await expect.element(button).toBeEnabled();
  mockFetch({ 'GET /api/v1/random': () => Promise.reject('offline') });
  await button.click();
  await expect.element(screen.getByRole('alert')).toHaveTextContent('Couldn’t open a random article: offline');
  mockFetch({
    'GET /api/v1/random': {
      pack: 'knots_en_all',
      title: 'Bowline',
      path: 'Bowline',
      url: '/wiki/knots_en_all/Bowline',
    },
  });
  await button.click();
  await expect.poll(() => route.path).toBe('/wiki/knots_en_all/Bowline');
  await expect.element(screen.getByRole('alert')).not.toBeInTheDocument();
  expect(f.calls).toHaveLength(1);
});
