import { expect, test } from 'vitest';
import { userEvent } from 'vitest/browser';
import { render } from 'vitest-browser-svelte';
import { formatDate } from '../lib/api';
import { library } from '../lib/books.svelte';
import { prefs } from '../lib/prefs.svelte';
import { route } from '../lib/router.svelte';
import { session } from '../lib/session.svelte';
import { json, mockFetch, pending } from '../test/fetch';
import { bookFixture, historyFixture, meFixture } from '../test/fixtures';
import Home from './Home.svelte';

const books = [
  bookFixture(),
  bookFixture({ id: 'id-sail', book: 'sail_en_all_2026-09', alias: 'sail_en_all', name: 'sail_en_all', title: 'Sail' }),
];

function loaded(list = books, error = '') {
  library.books = list;
  library.loaded = true;
  library.error = error;
}

test('says no books are installed when the library is empty', async () => {
  mockFetch();
  loaded([]);
  const screen = await render(Home);
  await expect.element(screen.getByText('No books are installed yet. Admins add packs in Settings.')).toBeVisible();
  await expect.element(screen.getByRole('button', { name: 'Random article' })).not.toBeInTheDocument();
  expect(document.title).toBe('Lorehouse');
});

test('says why the library couldn’t be loaded', async () => {
  mockFetch();
  loaded([], 'boom');
  const screen = await render(Home);
  await expect.element(screen.getByText('The library couldn’t be loaded: boom')).toBeVisible();
});

test('only old versions count as no books', async () => {
  mockFetch();
  loaded([bookFixture({ latest: false })]);
  const screen = await render(Home);
  await expect.element(screen.getByText(/No books are installed yet/)).toBeVisible();
});

test('shows the search box while the library loads, and hides recent history when signed out', async () => {
  const f = mockFetch();
  const screen = await render(Home);
  await expect.element(screen.getByRole('combobox', { name: 'Search', exact: true })).toHaveFocus();
  await expect.element(screen.getByText('Press / anywhere to search.')).toBeVisible();
  await expect.element(screen.getByRole('heading', { name: 'Recently viewed' })).not.toBeInTheDocument();
  expect(f.calls).toHaveLength(0);
});

test('picking a book saves it as the default', async () => {
  Object.assign(session, { status: 'signed-in', me: meFixture() });
  const f = mockFetch({ 'GET /api/me/history': { history: [] }, 'PUT /api/me/preferences': json(null, 204) });
  loaded();
  const screen = await render(Home);
  const picker = screen.getByRole('combobox', { name: 'Search in' });
  await expect.element(picker).toHaveValue('');
  await userEvent.selectOptions(picker, 'sail_en_all');
  expect(prefs.default_book).toBe('sail_en_all');
  await expect.poll(() => f.to('PUT', '/api/me/preferences')).toHaveLength(1);
  expect(f.to('PUT', '/api/me/preferences')[0].body).toMatchObject({ default_book: 'sail_en_all' });
});

test('the picker shows the synced preference', async () => {
  mockFetch();
  loaded();
  prefs.default_book = 'sail_en_all';
  const screen = await render(Home);
  await expect.element(screen.getByRole('combobox', { name: 'Search in' })).toHaveValue('sail_en_all');
});

test('lists recently viewed articles when signed in', async () => {
  Object.assign(session, { status: 'signed-in', me: meFixture() });
  const entries = [
    historyFixture(),
    historyFixture({ id: 2, title: 'Sheet bend', url: '/wiki/knots_en_all/Sheet_bend', viewed_at: 1_780_000_000 }),
  ];
  const f = mockFetch({ 'GET /api/me/history': { history: entries } });
  const screen = await render(Home);
  await expect.element(screen.getByRole('heading', { name: 'Recently viewed' })).toBeVisible();
  await expect
    .element(screen.getByRole('link', { name: 'Sheet bend' }))
    .toHaveAttribute('href', '/wiki/knots_en_all/Sheet_bend');
  await expect
    .element(screen.getByRole('link', { name: 'Bowline' }))
    .toHaveAttribute('href', '/wiki/knots_en_all/Bowline');
  await expect.element(screen.getByText(formatDate(1_780_000_000))).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'All history' })).toHaveAttribute('href', '/me/history');
  expect(f.calls[0].url).toBe('/api/me/history?limit=6');
});

test('works without recent history when it fails to load', async () => {
  Object.assign(session, { status: 'signed-in', me: meFixture() });
  const f = mockFetch({ 'GET /api/me/history': json({ error: 'down' }, 503) });
  loaded();
  const screen = await render(Home);
  await expect.poll(() => f.calls).toHaveLength(1);
  await expect.element(screen.getByRole('button', { name: 'Random article' })).toBeEnabled();
  await expect.element(screen.getByRole('heading', { name: 'Recently viewed' })).not.toBeInTheDocument();
  await expect.element(screen.getByRole('alert')).not.toBeInTheDocument();
});

test('Random article opens one from the default book', async () => {
  const f = mockFetch({
    'GET /api/v1/random': { book: 'sail_en_all', title: 'Reef', path: 'Reef', url: '/wiki/sail_en_all/Reef' },
  });
  loaded();
  prefs.default_book = 'sail_en_all';
  const screen = await render(Home);
  await screen.getByRole('button', { name: 'Random article' }).click();
  await expect.poll(() => route.path).toBe('/wiki/sail_en_all/Reef');
  expect(f.calls[0].url).toBe('/api/v1/random?book=sail_en_all');
});

test('Random article picks from every book without a default, and waits for the answer', async () => {
  const f = mockFetch({ 'GET /api/v1/random': pending });
  loaded();
  const screen = await render(Home);
  const button = screen.getByRole('button', { name: 'Random article' });
  await button.click();
  await expect.element(button).toBeDisabled();
  expect(f.calls[0].url).toBe('/api/v1/random');
});

test('a failed Random article says why, and clears on the next try', async () => {
  const f = mockFetch({ 'GET /api/v1/random': json({ error: 'no books' }, 503) });
  loaded();
  const screen = await render(Home);
  const button = screen.getByRole('button', { name: 'Random article' });
  await button.click();
  await expect.element(screen.getByRole('alert')).toHaveTextContent('no books');
  await expect.element(button).toBeEnabled();
  mockFetch({ 'GET /api/v1/random': () => Promise.reject('offline') });
  await button.click();
  await expect.element(screen.getByRole('alert')).toHaveTextContent('offline');
  mockFetch({
    'GET /api/v1/random': {
      book: 'knots_en_all',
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
