import { beforeEach, expect, test } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { session } from '../../lib/session.svelte';
import { json, mockFetch, type Call } from '../../test/fetch';
import { meFixture, settingsFixture } from '../../test/fixtures';
import Schedule from './Schedule.svelte';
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

async function setup(routes: Record<string, unknown> = {}) {
  admin.settings = settingsFixture({ quiet_hours: '01:00-06:00', bandwidth_limit_mbps: 20 });
  const f = mockFetch(routes);
  const s = await render(Schedule);
  return {
    f,
    s,
    schedule: s.getByRole('textbox', { name: /^Update schedule/ }),
    minFree: s.getByRole('spinbutton', { name: /^Minimum free space/ }),
    bandwidth: s.getByRole('spinbutton', { name: /^Bandwidth limit/ }),
    quiet: s.getByRole('textbox', { name: /^Quiet hours/ }),
    catalog: s.getByRole('textbox', { name: /^Catalog/ }),
    save: s.getByRole('button', { name: 'Save' }),
  };
}

test('nothing until the settings load', async () => {
  mockFetch();
  const s = await render(Schedule);
  expect(s.container.textContent?.trim()).toBe('');
});

test('shows the saved settings', async () => {
  const { schedule, minFree, bandwidth, quiet, catalog } = await setup();
  await expect.element(schedule).toHaveValue('0 4 * * *');
  await expect.element(minFree).toHaveValue(5);
  await expect.element(bandwidth).toHaveValue(20);
  await expect.element(quiet).toHaveValue('01:00-06:00');
  await expect.element(catalog).toHaveValue('https://library.kiwix.org/catalog/v2');
});

test('saving the edits, then showing what the server kept', async () => {
  const { f, s, schedule, minFree, bandwidth, quiet, catalog, save } = await setup({
    'PUT /api/admin/settings': (call: Call) =>
      settingsFixture({ ...(call.body as Partial<Settings>), schedule: '30 2 * * *' }),
  });
  await schedule.fill('30 2 * * *  ');
  await minFree.fill('10');
  await bandwidth.fill('0');
  await quiet.fill('');
  await catalog.fill('https://mirror.example.com/catalog');
  await save.click();
  await expect.element(s.getByRole('status')).toHaveTextContent('Saved.');
  const [call] = f.to('PUT', '/api/admin/settings');
  expect(call.body).toEqual({
    schedule: '30 2 * * *  ',
    catalog: 'https://mirror.example.com/catalog',
    min_free_gb: 10,
    bandwidth_limit_mbps: 0,
    quiet_hours: '',
  });
  expect(call.headers['x-csrf-token']).toBe('csrf-1');
  await expect.element(schedule).toHaveValue('30 2 * * *');
});

test('a refused save shows why and keeps the edits', async () => {
  const { f, s, quiet, save } = await setup({ 'PUT /api/admin/settings': json({ error: 'bad quiet hours' }, 400) });
  await quiet.fill('soon');
  await save.click();
  await expect.element(s.getByRole('status')).toHaveTextContent('bad quiet hours');
  await expect.element(quiet).toHaveValue('soon');
  mockFetch({
    'PUT /api/admin/settings': () => {
      throw 'offline';
    },
  });
  await save.click();
  await expect.element(s.getByRole('status')).toHaveTextContent('offline');
  expect(f.calls).toHaveLength(1);
});

test('the schedule is required', async () => {
  const { f, s, schedule, save } = await setup();
  await schedule.fill('');
  await save.click();
  expect(f.calls).toHaveLength(0);
  expect(s.getByRole('status').elements()).toHaveLength(0);
});
