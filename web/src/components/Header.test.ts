import { expect, test, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from '../lib/location';
import { navigate } from '../lib/router.svelte';
import { session } from '../lib/session.svelte';
import { json, mockFetch } from '../test/fetch';
import { meFixture } from '../test/fixtures';
import Header from './Header.svelte';

function signIn(over = {}) {
  Object.assign(session, { status: 'signed-in', me: meFixture(over) });
}

test('on the home page: no search box, and nothing while the session is checked', async () => {
  navigate('/');
  const screen = await render(Header);
  await expect.element(screen.getByRole('link', { name: 'Lorehouse' })).toHaveAttribute('href', '/');
  expect(screen.getByRole('search').query()).toBeNull();
  expect(screen.getByRole('navigation', { name: 'Account' }).element().children).toHaveLength(0);
});

test('a Collections link, marked current on the collections page', async () => {
  navigate('/');
  const screen = await render(Header);
  const collections = screen.getByRole('link', { name: 'Collections' });
  await expect.element(collections).toHaveAttribute('href', '/collections');
  await expect.element(collections).not.toHaveAttribute('aria-current');
  navigate('/collections');
  await expect.element(collections).toHaveAttribute('aria-current', 'page');
});

test('elsewhere: a search box with the query', async () => {
  navigate('/search?q=knots');
  const screen = await render(Header, { query: 'knots' });
  await expect.element(screen.getByRole('combobox', { name: 'Search' })).toHaveValue('knots');
});

test('signed out: a sign-in link back to this page', async () => {
  navigate('/wiki/knots_en_all/Bowline');
  session.status = 'signed-out';
  const screen = await render(Header);
  await expect
    .element(screen.getByRole('link', { name: 'Sign in' }))
    .toHaveAttribute('href', '/auth/login?rd=%2Fwiki%2Fknots_en_all%2FBowline');
});

test('sign-in unavailable: no link', async () => {
  session.status = 'unavailable';
  const screen = await render(Header);
  expect(screen.getByRole('link', { name: 'Sign in' }).query()).toBeNull();
});

test('signed in: an account menu', async () => {
  signIn();
  const screen = await render(Header);
  const summary = screen.getByLabelText('Ada, Account menu');
  await expect.element(summary).toMatchTextContent(/^A\s*Ada$/);
  await summary.click();
  const links = screen
    .getByRole('listitem')
    .elements()
    .map((li) => li.querySelector('a')?.getAttribute('href'));
  expect(links).toEqual(['/me', '/me/reading', '/me/history', '/me/account', undefined]);
});

test('admins also get Settings', async () => {
  signIn({ is_admin: true });
  const screen = await render(Header);
  await screen.getByLabelText('Ada, Account menu').click();
  await expect.element(screen.getByRole('link', { name: 'Settings' })).toHaveAttribute('href', '/settings');
});

test('falls back to the email, then to "?"', async () => {
  signIn({ name: '' });
  const screen = await render(Header);
  await expect
    .element(screen.getByLabelText('ada@example.com, Account menu'))
    .toMatchTextContent(/^A\s*ada@example\.com$/);
  session.me = meFixture({ name: '', email: '' });
  await expect.element(screen.getByLabelText(', Account menu')).toMatchTextContent(/^\?$/);
});

test('the initial is a whole character, even outside the BMP', async () => {
  signIn({ name: '😀 Ada' });
  const screen = await render(Header);
  await expect.element(screen.getByLabelText('😀 Ada, Account menu')).toMatchTextContent(/^😀\s*😀 Ada$/);
});

test('the menu closes on navigation', async () => {
  signIn();
  const screen = await render(Header);
  await screen.getByLabelText('Ada, Account menu').click();
  const menu = screen.getByRole('group').element() as HTMLDetailsElement;
  expect(menu.open).toBe(true);
  navigate('/search?q=x');
  await expect.poll(() => menu.open).toBe(false);
});

test('signing out goes where the server says', async () => {
  signIn();
  const assign = vi.spyOn(page, 'assign').mockImplementation(() => {});
  const f = mockFetch({ 'POST /auth/logout': { redirect: '/bye' } });
  const screen = await render(Header);
  await screen.getByLabelText('Ada, Account menu').click();
  await screen.getByRole('button', { name: 'Sign out' }).click();
  await expect.poll(() => assign.mock.calls).toEqual([['/bye']]);
  expect(f.calls[0].headers['x-csrf-token']).toBe('csrf-1');
  expect(screen.getByRole('alert').query()).toBeNull();
});

test('a failed sign-out says so', async () => {
  signIn();
  mockFetch({ 'POST /auth/logout': json({ error: 'down' }, 503) });
  const screen = await render(Header);
  await screen.getByLabelText('Ada, Account menu').click();
  await screen.getByRole('button', { name: 'Sign out' }).click();
  await expect
    .element(screen.getByRole('alert'))
    .toHaveTextContent('Couldn’t sign out. Reload the page and try again.');
});
