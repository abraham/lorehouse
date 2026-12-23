import { expect, test } from 'vitest';
import { userEvent } from 'vitest/browser';
import { render } from 'vitest-browser-svelte';
import { library } from '../lib/collections.svelte';
import { prefs } from '../lib/prefs.svelte';
import { route } from '../lib/router.svelte';
import { session } from '../lib/session.svelte';
import { json, mockFetch, pending } from '../test/fetch';
import { collectionFixture, meFixture } from '../test/fixtures';
import Home from './Home.svelte';

const collections = [
  collectionFixture(),
  collectionFixture({
    id: 'id-sail',
    collection: 'sail_en_all_2026-09',
    alias: 'sail_en_all',
    name: 'sail_en_all',
    title: 'Sail',
  }),
];

const loaded = (list = collections) => library.set(list);

test('says no collections are installed when the library is empty', async () => {
  mockFetch();
  loaded([]);
  const screen = await render(Home);
  await expect
    .element(screen.getByText('No collections are installed yet. Admins add packs in Settings.'))
    .toBeVisible();
  await expect.element(screen.getByRole('button', { name: 'Random article' })).not.toBeInTheDocument();
  expect(document.title).toBe('Lorehouse');
});

test('says why the library couldn’t be loaded, and tries again', async () => {
  mockFetch({ 'GET /api/v1/collections': { collections } });
  library.fail(new Error('boom'));
  const screen = await render(Home);
  await expect.element(screen.getByRole('alert')).toHaveTextContent('Couldn’t load the library: boom Try again');
  await screen.getByRole('button', { name: 'Try again' }).click();
  await expect.element(screen.getByRole('button', { name: 'Random article' })).toBeVisible();
  await expect.element(screen.getByRole('alert')).not.toBeInTheDocument();
});

test('only old versions count as no collections', async () => {
  mockFetch();
  loaded([collectionFixture({ latest: false })]);
  const screen = await render(Home);
  await expect.element(screen.getByText(/No collections are installed yet/)).toBeVisible();
});

test('shows the search box while the library loads', async () => {
  const f = mockFetch();
  const screen = await render(Home);
  await expect.element(screen.getByRole('combobox', { name: 'Search', exact: true })).toHaveFocus();
  await expect.element(screen.getByText('Press / anywhere to search.')).toBeVisible();
  expect(f.calls).toHaveLength(0);
});

test('picking a collection saves it as the default', async () => {
  session.set(meFixture());
  const f = mockFetch({ 'PUT /api/me/preferences': json(null, 204) });
  loaded();
  const screen = await render(Home);
  const picker = screen.getByRole('combobox', { name: 'Search in' });
  await expect.element(picker).toHaveValue('');
  await userEvent.selectOptions(picker, 'sail_en_all');
  expect(prefs.default_collection).toBe('sail_en_all');
  await expect.poll(() => f.to('PUT', '/api/me/preferences')).toHaveLength(1);
  expect(f.to('PUT', '/api/me/preferences')[0].body).toMatchObject({ default_collection: 'sail_en_all' });
});

test('the picker shows the synced preference', async () => {
  mockFetch();
  loaded();
  prefs.default_collection = 'sail_en_all';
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

test('Random article opens one from the default collection', async () => {
  const f = mockFetch({
    'GET /api/v1/random': { collection: 'sail_en_all', title: 'Reef', path: 'Reef', url: '/wiki/sail_en_all/Reef' },
  });
  loaded();
  prefs.default_collection = 'sail_en_all';
  const screen = await render(Home);
  await screen.getByRole('button', { name: 'Random article' }).click();
  await expect.poll(() => route.path).toBe('/wiki/sail_en_all/Reef');
  expect(f.calls[0].url).toBe('/api/v1/random?collection=sail_en_all');
});

test('Random article picks from every collection without a default, and waits for the answer', async () => {
  const f = mockFetch({ 'GET /api/v1/random': pending });
  loaded();
  const screen = await render(Home);
  const button = screen.getByRole('button', { name: 'Random article' });
  await button.click();
  await expect.element(button).toBeDisabled();
  expect(f.calls[0].url).toBe('/api/v1/random');
});

test('a failed Random article says why, and clears on the next try', async () => {
  const f = mockFetch({ 'GET /api/v1/random': json({ error: 'no collections' }, 503) });
  loaded();
  const screen = await render(Home);
  const button = screen.getByRole('button', { name: 'Random article' });
  await button.click();
  await expect.element(screen.getByRole('alert')).toHaveTextContent('Couldn’t open a random article: no collections');
  await expect.element(button).toBeEnabled();
  mockFetch({ 'GET /api/v1/random': () => Promise.reject('offline') });
  await button.click();
  await expect.element(screen.getByRole('alert')).toHaveTextContent('Couldn’t open a random article: offline');
  mockFetch({
    'GET /api/v1/random': {
      collection: 'knots_en_all',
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
