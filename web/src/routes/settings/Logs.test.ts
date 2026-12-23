import { beforeEach, expect, test, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from '../../lib/location';
import { json, mockFetch } from '../../test/fetch';
import { resetAdmin } from '../../test/admin';
import Logs from './Logs.svelte';
import { admin, when, type LogRecord } from './state.svelte';

const t = '2026-12-01T10:00:00Z';
const records: LogRecord[] = [
  { time: t, level: 'DEBUG', msg: 'noise' },
  { time: t, level: 'INFO', msg: 'update started', attrs: { trigger: 'schedule', packs: 2, ok: true } },
  { time: t, level: 'WARN', msg: 'low disk', attrs: { free: { gb: 3 } } },
  { time: t, level: 'ERROR', msg: 'download failed' },
  { time: t, level: 'NOTICE', msg: 'custom level' },
];

const audit = [
  { at: t, user: 'ada@example.com', action: 'settings.save', detail: { keep: 3, packs: ['a', 'b'] }, ip: '10.0.0.1' },
  { at: t, user: '', action: 'update.start', detail: {}, ip: '127.0.0.1' },
];

const routes = {
  'GET /api/admin/logs': { records },
  'GET /api/admin/whoami': { ip: '10.0.0.1', groups: ['admins'] },
  'GET /api/admin/audit?limit=100': { entries: audit },
};

beforeEach(() => {
  resetAdmin();
});

async function setup(over: Record<string, unknown> = {}) {
  const f = mockFetch({ ...routes, ...over });
  const s = await render(Logs);
  return { f, s, log: s.getByRole('region', { name: 'Log lines' }) };
}

const lines = (log: Element) =>
  [...log.querySelectorAll('.line')].map((l) => [...l.children].map((c) => c.textContent));

test('log lines, newest first, info and above', async () => {
  const { f, log } = await setup();
  await expect.poll(() => lines(log.element())).toHaveLength(4);
  expect(lines(log.element())).toEqual([
    [when(t), 'NOTICE', 'custom level', ''],
    [when(t), 'ERROR', 'download failed', ''],
    [when(t), 'WARN', 'low disk', 'free={"gb":3}'],
    [when(t), 'INFO', 'update started', 'trigger=schedule packs=2 ok=true'],
  ]);
  expect(f.fn.mock.calls.every(([, init]) => init?.cache === 'no-store')).toBe(true);
});

test('filtering by level', async () => {
  const { s, log } = await setup();
  await expect.poll(() => lines(log.element())).toHaveLength(4);
  await s.getByRole('combobox', { name: 'Level' }).selectOptions('WARN');
  expect(lines(log.element()).map((l) => l[2])).toEqual(['download failed', 'low disk']);
  await s.getByRole('combobox', { name: 'Level' }).selectOptions('ERROR');
  expect(lines(log.element()).map((l) => l[2])).toEqual(['download failed']);
});

test('no log lines yet, then live ones', async () => {
  const { log } = await setup({ 'GET /api/admin/logs': { records: [] } });
  await expect.element(log).toHaveTextContent('No log lines yet.');
  admin.logs.update((l) => [...l, { time: t, level: 'INFO', msg: 'live line' }]);
  await expect.poll(() => lines(log.element()).map((l) => l[2])).toEqual(['live line']);
});

test('the audit trail', async () => {
  const { s } = await setup();
  const rows = s.getByRole('row');
  await expect.poll(() => rows.elements()).toHaveLength(3);
  expect(rows.elements().map((r) => [...r.children].map((c) => c.textContent))).toEqual([
    ['When', 'Who', 'Action', 'Details', 'IP'],
    [when(t), 'ada@example.com', 'settings.save', 'keep=3 packs=["a","b"]', '10.0.0.1'],
    [when(t), '–', 'update.start', '', '127.0.0.1'],
  ]);
});

test('no audit entries yet, reloaded when an admin acts', async () => {
  let n = 0;
  const { f, s } = await setup({
    'GET /api/admin/audit?limit=100': () => (n++ ? { entries: audit } : { entries: [] }),
  });
  await expect.element(s.getByText('No admin actions yet.')).toBeVisible();
  admin.auditVersion++;
  await expect.element(s.getByText('settings.save')).toBeVisible();
  expect(f.to('GET', '/api/admin/audit')).toHaveLength(2);
});

test('a failed audit load, cleared by the next', async () => {
  let n = 0;
  const { s } = await setup({
    'GET /api/admin/audit?limit=100': () => {
      n++;
      if (n === 1) return json({ error: 'database locked' }, 500);
      if (n === 2) throw 'offline';
      return { entries: audit };
    },
  });
  await expect
    .element(s.getByRole('alert'))
    .toHaveTextContent('Couldn’t load the audit trail: database locked Try again');
  admin.auditVersion++;
  await expect.element(s.getByRole('alert')).toHaveTextContent('Couldn’t load the audit trail: offline Try again');
  admin.auditVersion++;
  await expect.element(s.getByText('settings.save')).toBeVisible();
  expect(s.getByRole('alert').elements()).toHaveLength(0);
});

test('what the server sees of this request', async () => {
  let answer!: (value: unknown) => void;
  const { s } = await setup({ 'GET /api/admin/whoami': () => new Promise((resolve) => (answer = resolve)) });
  await expect.element(s.getByText('Loading…')).toBeVisible();
  answer({ ip: '10.0.0.1', groups: ['admins'] });
  await expect
    .poll(() => s.container.querySelector('pre')?.textContent)
    .toBe(JSON.stringify({ ip: '10.0.0.1', groups: ['admins'] }, null, 2));
});

test('a failed whoami says so', async () => {
  const { s } = await setup({ 'GET /api/admin/whoami': json({ error: 'forbidden' }, 403) });
  await expect.element(s.getByRole('alert')).toHaveTextContent('Couldn’t load it: forbidden Try again');
});

test('a failed whoami that isn’t an Error', async () => {
  const { s } = await setup({
    'GET /api/admin/whoami': () => {
      throw 'offline';
    },
  });
  await expect.element(s.getByRole('alert')).toHaveTextContent('Couldn’t load it: offline Try again');
});

test('a failed log load says so', async () => {
  const { s, log } = await setup({ 'GET /api/admin/logs': json({ error: 'down' }, 503) });
  await expect.element(s.getByRole('alert')).toHaveTextContent('Couldn’t load the logs: down Try again');
  await expect.element(log).not.toBeInTheDocument();
  await expect.element(s.getByText('No log lines yet.')).not.toBeInTheDocument();
});

test('an expired admin sign-in sends the admin to sign in again', async () => {
  const assign = vi.spyOn(page, 'assign').mockImplementation(() => {});
  await setup({
    'GET /api/admin/whoami': json({ error: 'sign in again' }, 401),
    'GET /api/admin/audit?limit=100': json({ error: 'sign in again' }, 401),
  });
  await expect.poll(() => assign.mock.calls.length).toBe(2);
  expect(assign.mock.calls[0][0]).toMatch(/^\/auth\/login\?step_up=1&rd=/);
});
