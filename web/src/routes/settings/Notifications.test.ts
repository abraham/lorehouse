import { beforeEach, expect, test } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { session } from '../../lib/session.svelte';
import { json, mockFetch, pending, type Call } from '../../test/fetch';
import { resetAdmin } from '../../test/admin';
import { meFixture, settingsFixture } from '../../test/fixtures';
import Notifications from './Notifications.svelte';
import { admin, type Settings } from './state.svelte';

const notifyTest = 'POST /api/admin/notify/test';

beforeEach(() => {
  resetAdmin();
  session.set(meFixture({ is_admin: true }));
});

async function setup(routes: Record<string, unknown> = {}) {
  admin.settings.set(settingsFixture({ notify: { ntfy: 'https://ntfy.sh/lh', webhook: '', healthchecks: '' } }));
  const f = mockFetch(routes);
  const s = await render(Notifications);
  return {
    f,
    s,
    ntfy: s.getByRole('textbox', { name: 'ntfy topic URL' }),
    webhook: s.getByRole('textbox', { name: /^Webhook URL/ }),
    healthchecks: s.getByRole('textbox', { name: /^Healthchecks.io ping URL/ }),
    save: s.getByRole('button', { name: 'Save' }),
    send: s.getByRole('button', { name: 'Send a test' }),
  };
}

test('loading, then why the settings didn’t load, then the form', async () => {
  mockFetch({ 'GET /api/admin/settings': settingsFixture() });
  const s = await render(Notifications);
  await expect.element(s.getByText('Loading…')).toBeVisible();
  admin.settings.fail(new Error('down'));
  await expect.element(s.getByRole('alert')).toHaveTextContent('Couldn’t load the settings: down Try again');
  await s.getByRole('button', { name: 'Try again' }).click();
  await expect.element(s.getByRole('button', { name: 'Save' })).toBeVisible();
});

test('saving shows it’s under way, and can’t be sent twice', async () => {
  const { s, save } = await setup({ 'PUT /api/admin/settings': pending });
  await save.click();
  await expect.element(s.getByRole('status')).toHaveTextContent('Saving…');
  await expect.element(save).toBeDisabled();
});

test('saving the channels', async () => {
  const { f, s, ntfy, webhook, healthchecks, save } = await setup({
    'PUT /api/admin/settings': (call: Call) => settingsFixture(call.body as Partial<Settings>),
  });
  await expect.element(ntfy).toHaveValue('https://ntfy.sh/lh');
  await expect.element(webhook).toHaveValue('');
  await webhook.fill('https://example.com/hook');
  await healthchecks.fill('https://hc-ping.com/abc');
  await ntfy.fill('');
  await save.click();
  await expect.element(s.getByRole('status')).toHaveTextContent('Saved.');
  const [call] = f.to('PUT', '/api/admin/settings');
  expect(call.body).toEqual({
    notify: { ntfy: '', webhook: 'https://example.com/hook', healthchecks: 'https://hc-ping.com/abc' },
  });
  expect(call.headers['x-csrf-token']).toBe('csrf-1');
});

test('a refused save shows why', async () => {
  const { s, save } = await setup({ 'PUT /api/admin/settings': json({ error: 'not a URL' }, 400) });
  await save.click();
  await expect.element(s.getByRole('alert')).toHaveTextContent('not a URL');
  mockFetch({
    'PUT /api/admin/settings': () => {
      throw 'offline';
    },
  });
  await save.click();
  await expect.element(s.getByRole('alert')).toHaveTextContent('offline');
});

test('sending a test shows each channel’s result', async () => {
  const { f, s, send } = await setup({ [notifyTest]: { results: { ntfy: 'ok', webhook: '502 Bad Gateway' } } });
  await send.click();
  const items = s.getByRole('listitem');
  await expect.element(items.nth(0)).toHaveTextContent('ntfy: ok');
  await expect.element(items.nth(0).getByText('ok')).toHaveClass('badge good');
  await expect.element(items.nth(1)).toHaveTextContent('webhook: 502 Bad Gateway');
  await expect.element(items.nth(1).getByText('502 Bad Gateway')).toHaveClass('badge bad');
  expect(f.to('POST', '/api/admin/notify/test')[0].headers['x-csrf-token']).toBe('csrf-1');

  // The old results go while the next test runs.
  mockFetch({ [notifyTest]: pending });
  await send.click();
  await expect.element(s.getByRole('list')).not.toBeInTheDocument();
  await expect.element(s.getByRole('status')).toHaveTextContent('Sending a test…');
  await expect.element(send).toBeDisabled();
});

test('a test with nothing configured', async () => {
  const { s, send } = await setup({ [notifyTest]: { results: {} } });
  await send.click();
  await expect.element(s.getByText('Nothing is configured yet. Save first, then test.')).toBeVisible();
});

test('a failed test shows why', async () => {
  const { s, send } = await setup({ [notifyTest]: json({ error: 'too many tests' }, 429) });
  await send.click();
  await expect.element(s.getByRole('alert')).toHaveTextContent('Couldn’t send a test: too many tests');
  mockFetch({
    [notifyTest]: () => {
      throw 'offline';
    },
  });
  await send.click();
  await expect.element(s.getByRole('alert')).toHaveTextContent('Couldn’t send a test: offline');
  expect(s.getByRole('list').elements()).toHaveLength(0);
});
