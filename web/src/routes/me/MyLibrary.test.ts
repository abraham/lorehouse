import { expect, test } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { navigate } from '../../lib/router.svelte';
import { session } from '../../lib/session.svelte';
import { mockFetch, pending } from '../../test/fetch';
import { meFixture } from '../../test/fixtures';
import MyLibrary from './MyLibrary.svelte';

async function open(path: string, state: 'checking' | 'signed-in' | 'signed-out' | 'unavailable' = 'signed-in') {
  if (state === 'signed-in') session.set(meFixture());
  else if (state === 'signed-out') session.set(null);
  else if (state === 'unavailable') session.fail(new Error('sign_in_unavailable'));
  const f = mockFetch({ 'GET /api/me/bookmarks': pending, 'GET /api/me/history': pending });
  navigate(path);
  const screen = await render(MyLibrary);
  return { f, screen };
}

test('shows Loading… while the session is checked', async () => {
  const { screen, f } = await open('/me', 'checking');
  await expect.element(screen.getByRole('heading', { name: 'My library' })).toBeVisible();
  await expect.element(screen.getByText('Loading…')).toBeVisible();
  await expect.element(screen.getByRole('navigation', { name: 'My library' })).not.toBeInTheDocument();
  expect(f.calls).toHaveLength(0);
});

test('asks to sign in when signed out, returning to this tab', async () => {
  const { screen, f } = await open('/me/reading', 'signed-out');
  await expect
    .element(screen.getByRole('link', { name: 'Sign in' }))
    .toHaveAttribute('href', '/auth/login?rd=%2Fme%2Freading');
  await expect.element(screen.getByText(/to see your bookmarks, reading list and history/)).toBeVisible();
  expect(f.calls).toHaveLength(0);
});

test('says when sign-in is unavailable, and tries again', async () => {
  const { screen } = await open('/me/account', 'unavailable');
  await expect
    .element(screen.getByRole('alert'))
    .toHaveTextContent('Couldn’t load your account: sign_in_unavailable Try again');
  await expect.element(screen.getByRole('link', { name: 'Sign in' })).not.toBeInTheDocument();
  const f = mockFetch({ 'GET /api/me': meFixture(), 'GET /api/me/preferences': {} });
  await screen.getByRole('button', { name: 'Try again' }).click();
  await expect.element(screen.getByRole('navigation', { name: 'My library' })).toBeVisible();
  await expect.poll(() => f.to('GET', '/api/me/preferences')).toHaveLength(1);
});

const tabs = [
  { path: '/me', label: 'Bookmarks', request: '/api/me/bookmarks?list=bookmarks&sort=newest&limit=50&offset=0' },
  {
    path: '/me/reading',
    label: 'Reading list',
    request: '/api/me/bookmarks?list=reading&sort=newest&limit=50&offset=0&read=false',
  },
  { path: '/me/history', label: 'History', request: '/api/me/history?limit=100' },
];

for (const tab of tabs) {
  test(`${tab.path} shows the ${tab.label} tab`, async () => {
    const { screen, f } = await open(tab.path);
    const nav = screen.getByRole('navigation', { name: 'My library' });
    await expect.element(nav.getByRole('link', { name: tab.label })).toHaveAttribute('aria-current', 'page');
    expect(
      nav
        .getByRole('link')
        .elements()
        .filter((a) => a.hasAttribute('aria-current')),
    ).toHaveLength(1);
    await expect.poll(() => f.calls.map((c) => c.url)).toEqual([tab.request]);
    expect(document.title).toBe(`${tab.label} – Lorehouse`);
  });
}

test('links every tab', async () => {
  const { screen } = await open('/me');
  const links = screen.getByRole('navigation', { name: 'My library' }).getByRole('link').elements();
  expect(links.map((a) => [a.textContent, a.getAttribute('href')])).toEqual([
    ['Bookmarks', '/me'],
    ['Reading list', '/me/reading'],
    ['History', '/me/history'],
    ['Account', '/me/account'],
  ]);
});

test('/me/account shows the account tab', async () => {
  const { screen, f } = await open('/me/account');
  await expect.element(screen.getByRole('link', { name: 'Account' })).toHaveAttribute('aria-current', 'page');
  await expect.element(screen.getByRole('button', { name: 'Sign out other devices' })).toBeVisible();
  expect(f.calls).toHaveLength(0);
  expect(document.title).toBe('Account – Lorehouse');
});

test('a trailing slash picks the same tab', async () => {
  const { screen } = await open('/me/history/');
  await expect.element(screen.getByRole('link', { name: 'History' })).toHaveAttribute('aria-current', 'page');
  await expect.element(screen.getByRole('button', { name: 'Pause history' })).toBeVisible();
});

test('switching tabs swaps the page', async () => {
  const { screen } = await open('/me');
  await expect.element(screen.getByRole('combobox', { name: 'Sort' })).toBeVisible();
  navigate('/me/history');
  await expect.element(screen.getByRole('button', { name: 'Pause history' })).toBeVisible();
  await expect.element(screen.getByRole('combobox', { name: 'Sort' })).not.toBeInTheDocument();
});

test('an unknown tab links back to the bookmarks', async () => {
  const { screen } = await open('/me/nope');
  await expect.element(screen.getByText(/Page not found/)).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Back to your bookmarks' })).toHaveAttribute('href', '/me');
  expect(screen.container.querySelector('[aria-current]')).toBeNull();
  expect(document.title).toBe('My library – Lorehouse');
});
