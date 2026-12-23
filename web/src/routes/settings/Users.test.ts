import { beforeEach, expect, test, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from '../../lib/location';
import { session } from '../../lib/session.svelte';
import { json, mockFetch, type Call } from '../../test/fetch';
import { resetAdmin } from '../../test/admin';
import { meFixture, settingsFixture, statusFixture } from '../../test/fixtures';
import Users from './Users.svelte';
import { admin, type Settings } from './state.svelte';

const revoke = 'POST /api/admin/sessions/revoke-all';

beforeEach(() => {
  resetAdmin();
  session.set(meFixture({ is_admin: true }));
});

async function setup(routes: Record<string, unknown> = {}) {
  admin.status.set(statusFixture());
  admin.settings.set(settingsFixture({ users: { history_retention_days: 90, inactive_user_days: 365 } }));
  const f = mockFetch(routes);
  const s = await render(Users);
  return { f, s };
}

test('each part loads on its own; signing everyone out needs neither', async () => {
  mockFetch();
  const s = await render(Users);
  expect(s.getByText('Loading…').elements()).toHaveLength(2);
  expect(s.getByRole('spinbutton').elements()).toHaveLength(0);
  await expect.element(s.getByRole('button', { name: 'Sign out everyone' })).toBeEnabled();
  admin.status.fail(new Error('down'));
  admin.settings.set(settingsFixture());
  await expect.element(s.getByRole('alert')).toHaveTextContent('Couldn’t load the totals: down Try again');
  await expect.element(s.getByRole('spinbutton').first()).toBeVisible();
  mockFetch({ 'GET /api/admin/status': statusFixture() });
  await s.getByRole('button', { name: 'Try again' }).click();
  await expect.element(s.getByText(/^2 users ·/)).toBeVisible();
});

test('totals only', async () => {
  const { s } = await setup();
  await expect
    .element(s.getByText(/users ·/))
    .toHaveTextContent('2 users · 3 bookmarks and reading-list entries · 4 history entries');
});

test('saving the privacy settings', async () => {
  const { f, s } = await setup({
    'PUT /api/admin/settings': (call: Call) => settingsFixture(call.body as Partial<Settings>),
  });
  const history = s.getByRole('spinbutton', { name: /^Keep history for/ });
  const inactive = s.getByRole('spinbutton', { name: /^Delete users inactive for/ });
  await expect.element(history).toHaveValue(90);
  await expect.element(inactive).toHaveValue(365);
  await history.fill('30');
  await inactive.fill('0');
  await s.getByRole('button', { name: 'Save' }).click();
  await expect.element(s.getByRole('status')).toHaveTextContent('Saved.');
  const [call] = f.to('PUT', '/api/admin/settings');
  expect(call.body).toEqual({ users: { history_retention_days: 30, inactive_user_days: 0 } });
  expect(call.headers['x-csrf-token']).toBe('csrf-1');
});

test('a refused save shows why', async () => {
  const { s } = await setup({ 'PUT /api/admin/settings': json({ error: 'too long' }, 400) });
  const save = s.getByRole('button', { name: 'Save' });
  await save.click();
  await expect.element(s.getByRole('alert')).toHaveTextContent('too long');
  mockFetch({
    'PUT /api/admin/settings': () => {
      throw 'offline';
    },
  });
  await save.click();
  await expect.element(s.getByRole('alert')).toHaveTextContent('offline');
});

test('signing everyone out asks first, then leaves', async () => {
  const assign = vi.spyOn(page, 'assign').mockImplementation(() => {});
  const confirm = vi.fn(() => false);
  vi.stubGlobal('confirm', confirm);
  const { f, s } = await setup({ [revoke]: json(null, 204) });
  const button = s.getByRole('button', { name: 'Sign out everyone' });
  await button.click();
  expect(confirm).toHaveBeenCalledWith('Sign out everyone, including you?');
  expect(f.calls).toHaveLength(0);
  confirm.mockReturnValue(true);
  await button.click();
  await expect.poll(() => assign.mock.calls).toEqual([['/']]);
  const [call] = f.to('POST', '/api/admin/sessions/revoke-all');
  expect(call.headers['x-csrf-token']).toBe('csrf-1');
});

test('a failed sign-out shows why and stays', async () => {
  const assign = vi.spyOn(page, 'assign').mockImplementation(() => {});
  vi.stubGlobal('confirm', () => true);
  const { s } = await setup({ [revoke]: json({ error: 'database locked' }, 500) });
  const button = s.getByRole('button', { name: 'Sign out everyone' });
  await button.click();
  await expect.element(s.getByRole('alert')).toHaveTextContent('database locked');
  mockFetch({
    [revoke]: () => {
      throw 'offline';
    },
  });
  await button.click();
  await expect.element(s.getByRole('alert')).toHaveTextContent('offline');
  expect(assign).not.toHaveBeenCalled();
});
