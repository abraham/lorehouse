import { expect, test, vi } from 'vitest';
import { userEvent } from 'vitest/browser';
import { render } from 'vitest-browser-svelte';
import { library } from '../../lib/collections.svelte';
import { page as browserPage } from '../../lib/location';
import { prefs, prefsLoad } from '../../lib/prefs.svelte';
import { session } from '../../lib/session.svelte';
import { json, mockFetch } from '../../test/fetch';
import { collectionFixture, meFixture } from '../../test/fixtures';
import Account from './Account.svelte';

async function setup(routes: Record<string, unknown> = {}, me = meFixture()) {
  session.set(me);
  const f = mockFetch({ 'PUT /api/me/preferences': json(null, 204), ...routes });
  const screen = await render(Account);
  return { f, screen };
}

test('names the account by name and email', async () => {
  const { screen } = await setup();
  await expect.element(screen.getByText(/Signed in as/)).toHaveTextContent('Signed in as Ada (ada@example.com).');
});

test('names the account by email alone without a name', async () => {
  const { screen } = await setup({}, meFixture({ name: '' }));
  await expect.element(screen.getByText(/Signed in as/)).toHaveTextContent('Signed in as ada@example.com.');
});

test('names the account by name alone without an email', async () => {
  const { screen } = await setup({}, meFixture({ email: '' }));
  await expect.element(screen.getByText(/Signed in as/)).toHaveTextContent('Signed in as Ada.');
});

test('without a session it shows only the settings', async () => {
  mockFetch();
  const screen = await render(Account);
  await expect.element(screen.getByRole('heading', { name: 'Reading' })).toBeVisible();
  await expect.element(screen.getByText(/Signed in as/)).not.toBeInTheDocument();
});

test('shows the current preferences', async () => {
  library.set([collectionFixture()]);
  Object.assign(prefs, { theme: 'dark', font_size: 20, width: 'wide', default_collection: 'knots_en_all' });
  const { screen } = await setup();
  await expect.element(screen.getByRole('combobox', { name: 'Theme' })).toHaveValue('dark');
  await expect.element(screen.getByRole('slider', { name: /Text size/ })).toHaveValue('20');
  await expect.element(screen.getByText('20px')).toBeVisible();
  await expect.element(screen.getByRole('combobox', { name: 'Page width' })).toHaveValue('wide');
  await expect.element(screen.getByRole('combobox', { name: 'Default collection' })).toHaveValue('knots_en_all');
  expect(screen.container.querySelector('label label')).toBeNull();
  await expect.element(screen.getByRole('alert')).not.toBeInTheDocument();
});

test('changing a preference saves and syncs it', async () => {
  library.set([collectionFixture()]);
  const { f, screen } = await setup();
  await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Theme' }), 'light');
  await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Page width' }), 'narrow');
  await userEvent.selectOptions(screen.getByRole('combobox', { name: /Default collection/ }), 'knots_en_all');
  const size = screen.getByRole('slider', { name: /Text size/ }).element() as HTMLInputElement;
  size.value = '22';
  size.dispatchEvent(new Event('change', { bubbles: true }));
  await expect.element(screen.getByText('22px')).toBeVisible();
  expect(prefs).toEqual({ theme: 'light', font_size: 22, width: 'narrow', default_collection: 'knots_en_all' });
  await expect.poll(() => f.to('PUT', '/api/me/preferences')).toHaveLength(4);
  expect(f.to('PUT', '/api/me/preferences')[3].body).toEqual({
    theme: 'light',
    font_size: 22,
    width: 'narrow',
    default_collection: 'knots_en_all',
  });
});

test('says when preferences couldn’t sync', async () => {
  const { screen } = await setup({ 'PUT /api/me/preferences': json({ error: 'offline' }, 503) });
  await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Theme' }), 'dark');
  await expect
    .element(screen.getByRole('alert'))
    .toHaveTextContent('Saved on this device only; syncing failed: offline Try again');
  const f = mockFetch({ 'PUT /api/me/preferences': json(null, 204) });
  await screen.getByRole('button', { name: 'Try again' }).click();
  await expect.element(screen.getByRole('status')).toHaveTextContent('Saved.');
  expect(f.calls[0].body).toMatchObject({ theme: 'dark' });
});

test('says when the synced preferences couldn’t load, and tries again', async () => {
  prefsLoad.fail(new Error('down'));
  const { screen } = await setup({ 'GET /api/me/preferences': { theme: 'dark' } });
  await expect
    .element(screen.getByRole('alert'))
    .toHaveTextContent('Showing this device’s preferences; couldn’t load the synced ones: down Try again');
  await screen.getByRole('button', { name: 'Try again' }).click();
  await expect.element(screen.getByRole('combobox', { name: 'Theme' })).toHaveValue('dark');
  await expect.element(screen.getByRole('alert')).not.toBeInTheDocument();
});

test('signs out other devices and says how many', async () => {
  const { f, screen } = await setup({ 'POST /api/me/sessions/revoke-others': { revoked: 3 } });
  await screen.getByRole('button', { name: 'Sign out other devices' }).click();
  await expect.element(screen.getByRole('status')).toHaveTextContent('Signed out 3 other sessions.');
  expect(f.calls[0].headers['x-csrf-token']).toBe('csrf-1');
});

test('says “session” for one other device', async () => {
  const { screen } = await setup({ 'POST /api/me/sessions/revoke-others': { revoked: 1 } });
  await screen.getByRole('button', { name: 'Sign out other devices' }).click();
  await expect.element(screen.getByRole('status')).toHaveTextContent('Signed out 1 other session.');
});

test('a failed sign-out of other devices says so', async () => {
  const { screen } = await setup({ 'POST /api/me/sessions/revoke-others': json({ error: 'no' }, 500) });
  await screen.getByRole('button', { name: 'Sign out other devices' }).click();
  await expect.element(screen.getByRole('alert')).toHaveTextContent('no');
});

test('Sign out leaves for where the server says', async () => {
  const assign = vi.spyOn(browserPage, 'assign').mockImplementation(() => {});
  const { f, screen } = await setup({ 'POST /auth/logout': { redirect: '/goodbye' } });
  await screen.getByRole('button', { name: 'Sign out', exact: true }).click();
  await expect.poll(() => assign.mock.calls).toEqual([['/goodbye']]);
  expect(f.to('POST', '/auth/logout')).toHaveLength(1);
});

test('a failed sign-out says so', async () => {
  const assign = vi.spyOn(browserPage, 'assign').mockImplementation(() => {});
  const { screen } = await setup({ 'POST /auth/logout': json({ error: 'no' }, 500) });
  await screen.getByRole('button', { name: 'Sign out', exact: true }).click();
  await expect
    .element(screen.getByRole('alert'))
    .toHaveTextContent('Couldn’t sign out. Reload the page and try again.');
  expect(assign).not.toHaveBeenCalled();
});

test('deleting data asks first and does nothing when declined', async () => {
  const ask = vi.fn(() => false);
  vi.stubGlobal('confirm', ask);
  const assign = vi.spyOn(browserPage, 'assign').mockImplementation(() => {});
  const { f, screen } = await setup({ 'DELETE /api/me': json(null, 204) });
  await screen.getByRole('button', { name: 'Delete my data' }).click();
  expect(ask).toHaveBeenCalledOnce();
  expect(f.calls).toHaveLength(0);
  expect(assign).not.toHaveBeenCalled();
});

test('deleting data deletes the account and goes home', async () => {
  vi.stubGlobal('confirm', () => true);
  const assign = vi.spyOn(browserPage, 'assign').mockImplementation(() => {});
  const { f, screen } = await setup({ 'DELETE /api/me': json(null, 204) });
  await screen.getByRole('button', { name: 'Delete my data' }).click();
  await expect.poll(() => assign.mock.calls).toEqual([['/']]);
  expect(f.to('DELETE', '/api/me')[0].headers['x-csrf-token']).toBe('csrf-1');
});

test('a failed delete says so and stays', async () => {
  vi.stubGlobal('confirm', () => true);
  const assign = vi.spyOn(browserPage, 'assign').mockImplementation(() => {});
  const { screen } = await setup({ 'DELETE /api/me': json({ error: 'no' }, 500) });
  await screen.getByRole('button', { name: 'Delete my data' }).click();
  await expect.element(screen.getByRole('alert')).toHaveTextContent('no');
  expect(assign).not.toHaveBeenCalled();
});
