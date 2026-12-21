import { beforeEach, expect, test } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { session } from '../../lib/session.svelte';
import { json, mockFetch, type Call } from '../../test/fetch';
import { meFixture, settingsFixture } from '../../test/fixtures';
import MCP from './MCP.svelte';
import { admin, type Settings } from './state.svelte';

beforeEach(() => {
  Object.assign(admin, {
    status: null,
    settings: null,
    index: { collection: '', progress: 0 },
    logs: [],
    auditVersion: 0,
    live: false,
    error: '',
  });
  session.me = meFixture({ is_admin: true });
});

test('shows the endpoint, and no form until the settings load', async () => {
  mockFetch();
  const s = await render(MCP);
  await expect.element(s.getByText(`${location.origin}/mcp`)).toBeVisible();
  expect(s.getByRole('checkbox').elements()).toHaveLength(0);
});

test('shows and saves the MCP settings', async () => {
  admin.settings = settingsFixture();
  const f = mockFetch({
    'PUT /api/admin/settings': (call: Call) => settingsFixture(call.body as Partial<Settings>),
  });
  const s = await render(MCP);
  const enabled = s.getByRole('checkbox', { name: 'Enabled' });
  const rate = s.getByRole('spinbutton', { name: 'Requests per minute, per IP' });
  const concurrency = s.getByRole('spinbutton', { name: 'Requests at once, per IP' });
  await expect.element(enabled).toBeChecked();
  await expect.element(rate).toHaveValue(60);
  await expect.element(concurrency).toHaveValue(4);
  await enabled.click();
  await rate.fill('120');
  await concurrency.fill('2');
  await s.getByRole('button', { name: 'Save' }).click();
  await expect.element(s.getByRole('status')).toHaveTextContent('MCP settings saved.');
  const [call] = f.to('PUT', '/api/admin/settings');
  expect(call.body).toEqual({ mcp: { enabled: false, rate_per_min: 120, concurrency_per_ip: 2 } });
  expect(call.headers['x-csrf-token']).toBe('csrf-1');
  expect(admin.settings.mcp.enabled).toBe(false);
  await expect.element(enabled).not.toBeChecked();
});

test('a refused save shows why', async () => {
  admin.settings = settingsFixture();
  mockFetch({ 'PUT /api/admin/settings': json({ error: 'rate too high' }, 400) });
  const s = await render(MCP);
  const save = s.getByRole('button', { name: 'Save' });
  await save.click();
  await expect.element(s.getByRole('status')).toHaveTextContent('rate too high');
  mockFetch({
    'PUT /api/admin/settings': () => {
      throw 'offline';
    },
  });
  await save.click();
  await expect.element(s.getByRole('status')).toHaveTextContent('offline');
});
