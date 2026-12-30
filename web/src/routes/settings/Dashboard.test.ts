import { beforeEach, expect, test, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { session } from '../../lib/session.svelte';
import { json, mockFetch, pending } from '../../test/fetch';
import { resetAdmin } from '../../test/admin';
import { versionFixture, meFixture, statusFixture } from '../../test/fixtures';
import Dashboard from './Dashboard.svelte';
import { admin, loadStatus, when, type Run, type Status, type UpdaterStatus } from './state.svelte';

const file = 'wiki en/all.zim';
const encoded = encodeURIComponent(file);

const run = (over: Partial<Run> = {}): Run => ({
  id: 1,
  trigger: 'schedule',
  started_at: '2026-12-01T04:00:00Z',
  finished_at: '2026-12-01T04:30:00Z',
  status: 'ok',
  bytes: 0,
  detail: null,
  ...over,
});

const downloading = (over: Partial<UpdaterStatus> = {}): UpdaterStatus => ({
  running: true,
  trigger: 'manual',
  pack: 'wikipedia_en_all',
  file,
  phase: 'download',
  done: 2e9,
  total: 8e9,
  bytes_per_sec: 5e6,
  eta_seconds: 1200,
  ...over,
});

beforeEach(() => {
  resetAdmin();
  session.set(meFixture({ is_admin: true }));
});

function setup(status: Status | null, routes: Record<string, unknown> = {}) {
  if (status) admin.status.set(status);
  const f = mockFetch({ 'GET /api/admin/status': status, ...routes });
  return { f, screen: render(Dashboard) };
}

test('loading, then a failure with a way to try again', async () => {
  const { screen } = setup(null);
  const s = await screen;
  await expect.element(s.getByText('Loading…')).toBeVisible();
  admin.status.fail(new Error('down'));
  await expect.element(s.getByRole('alert')).toHaveTextContent('Couldn’t load the status: down Try again');
  await expect.element(s.getByText('Loading…')).not.toBeInTheDocument();
  mockFetch({ 'GET /api/admin/status': statusFixture() });
  await s.getByRole('button', { name: 'Try again' }).click();
  await expect.element(s.getByRole('heading', { name: 'Recent runs' })).toBeVisible();
});

test('a failed refresh keeps showing the last status', async () => {
  const s = await setup(statusFixture(), { 'GET /api/admin/status': json({ error: 'down' }, 503) }).screen;
  await loadStatus();
  await expect.element(s.getByRole('alert')).toHaveTextContent('Couldn’t load the status: down Try again');
  await expect.element(s.getByRole('heading', { name: 'Recent runs' })).toBeVisible();
});

test('starting an update', async () => {
  const { f, screen } = setup(statusFixture(), { 'POST /api/admin/update': json(null, 204) });
  await (await screen).getByRole('button', { name: 'Update now' }).click();
  await expect.element((await screen).getByRole('status')).toHaveTextContent('Update started.');
  const [call] = f.to('POST', '/api/admin/update');
  expect(call.headers['x-csrf-token']).toBe('csrf-1');
  await expect.poll(() => f.to('GET', '/api/admin/status')).toHaveLength(1);
});

test('a failed action shows why', async () => {
  const { f, screen } = setup(statusFixture(), { 'POST /api/admin/update': json({ error: 'already running' }, 409) });
  await (await screen).getByRole('button', { name: 'Update now' }).click();
  await expect.element((await screen).getByRole('alert')).toHaveTextContent('already running');
  expect(f.to('GET', '/api/admin/status')).toHaveLength(0);
});

test('a failure that isn’t an Error, and the notice clears on the next action', async () => {
  const { screen } = setup(statusFixture(), {
    'POST /api/admin/update': () => {
      throw 'offline';
    },
  });
  const s = await screen;
  await s.getByRole('button', { name: 'Update now' }).click();
  await expect.element(s.getByRole('alert')).toHaveTextContent('offline');
  mockFetch({ 'POST /api/admin/update': pending });
  await s.getByRole('button', { name: 'Update now' }).click();
  await expect.element(s.getByRole('alert')).not.toBeInTheDocument();
  await expect.element(s.getByRole('status')).toHaveTextContent('Working…');
  await expect.element(s.getByRole('button', { name: 'Update now' })).toBeDisabled();
});

test('a download in progress', async () => {
  const screen = await setup(statusFixture({ updater: downloading() })).screen;
  await expect.element(screen.getByText('Running (manual)')).toBeVisible();
  expect(screen.getByRole('button', { name: 'Update now' }).elements()).toHaveLength(0);
  await expect.element(screen.getByText(/wikipedia_en_all/)).toHaveTextContent(`wikipedia_en_all · download · ${file}`);
  const bar = screen.getByRole('progressbar', { name: 'Download progress' });
  await expect.element(bar).toHaveAttribute('max', '8000000000');
  await expect.element(bar).toHaveAttribute('value', '2000000000');
  await expect.element(screen.getByText(/of 8.0 GB/)).toHaveTextContent('2.0 GB of 8.0 GB · 5.0 MB/s · 20 min left');
  await expect.element(screen.getByRole('button', { name: 'Pause' })).toBeVisible();
});

test('concurrent downloads show separate progress and controls', async () => {
  const otherFile = 'other.zim';
  const { f, screen } = setup(
    statusFixture({
      updater: {
        running: true,
        active: [
          downloading({ paused: true }),
          { pack: 'other', file: otherFile, phase: 'download', done: 10, total: 20 },
        ],
      },
    }),
    { [`POST /api/admin/downloads/${otherFile}/pause`]: json(null, 204) },
  );
  const s = await screen;
  const first = s.getByRole('group', { name: 'wikipedia_en_all' });
  const second = s.getByRole('group', { name: 'other' });
  await expect.element(first.getByRole('progressbar')).toHaveAttribute('value', '2000000000');
  await expect.element(first.getByRole('button', { name: 'Resume' })).toBeVisible();
  await expect.element(second.getByRole('progressbar')).toHaveAttribute('value', '10');
  await second.getByRole('button', { name: 'Pause' }).click();
  expect(f.to('POST', `/api/admin/downloads/${otherFile}/pause`)).toHaveLength(1);
  expect(f.to('POST', `/api/admin/downloads/${encoded}/pause`)).toHaveLength(0);
});

test('pausing and resuming the download', async () => {
  const { f, screen } = setup(statusFixture({ updater: downloading() }), {
    [`POST /api/admin/downloads/${encoded}/pause`]: json(null, 204),
    [`POST /api/admin/downloads/${encoded}/resume`]: json(null, 204),
  });
  const s = await screen;
  await s.getByRole('button', { name: 'Pause' }).click();
  await expect.element(s.getByRole('status')).toHaveTextContent('Paused.');
  expect(f.to('POST', `/api/admin/downloads/${encoded}/pause`)).toHaveLength(1);

  admin.status.data!.updater = downloading({ paused: true });
  await expect.element(s.getByText(/wikipedia_en_all/)).toHaveTextContent(`wikipedia_en_all · paused · ${file}`);
  await expect.element(s.getByText(/of 8.0 GB/)).toHaveTextContent('2.0 GB of 8.0 GB');
  await s.getByRole('button', { name: 'Resume' }).click();
  await expect.element(s.getByRole('status')).toHaveTextContent('Resumed.');
  expect(f.to('POST', `/api/admin/downloads/${encoded}/resume`)).toHaveLength(1);
});

test('cancelling the download asks first', async () => {
  const confirm = vi.fn(() => false);
  vi.stubGlobal('confirm', confirm);
  const { f, screen } = setup(statusFixture({ updater: downloading() }), {
    [`POST /api/admin/downloads/${encoded}/cancel`]: json(null, 204),
  });
  const s = await screen;
  const cancel = s.getByRole('button', { name: 'Cancel download' });
  await cancel.click();
  expect(confirm).toHaveBeenCalledWith('Cancel this download and delete what has been downloaded?');
  expect(f.to('POST', `/api/admin/downloads/${encoded}/cancel`)).toHaveLength(0);
  confirm.mockReturnValue(true);
  await cancel.click();
  await expect.element(s.getByRole('status')).toHaveTextContent('Cancelled.');
  expect(f.to('POST', `/api/admin/downloads/${encoded}/cancel`)).toHaveLength(1);
});

test('a download that hasn’t started yet shows no progress', async () => {
  const screen = await setup(statusFixture({ updater: downloading({ done: undefined, bytes_per_sec: 0 }) })).screen;
  await expect.element(screen.getByRole('progressbar').first()).toHaveAttribute('value', '0');
  await expect.element(screen.getByText(/of 8.0 GB/)).toHaveTextContent('0 B of 8.0 GB');
});

test('other phases show no download controls', async () => {
  const screen = await setup(statusFixture({ updater: { running: true, phase: 'index', pack: undefined }, disk: {} }))
    .screen;
  await expect.element(screen.getByText('Running', { exact: true })).toBeVisible();
  await expect.element(screen.getByText('index')).toBeVisible();
  expect(screen.getByRole('progressbar').elements()).toHaveLength(0);
  expect(screen.getByRole('button', { name: 'Pause' }).elements()).toHaveLength(0);
});

test('a download whose size is unknown shows no progress', async () => {
  const screen = await setup(statusFixture({ updater: downloading({ total: 0 }), disk: {} })).screen;
  await expect.element(screen.getByText('download')).toBeVisible();
  expect(screen.getByRole('progressbar').elements()).toHaveLength(0);
});

test('the last finished run, its error and the next run', async () => {
  const runs = [
    run({ id: 3, status: 'running', finished_at: undefined }),
    run({ id: 2, status: 'failed', error: 'disk full' }),
    run({ id: 1 }),
  ];
  const next = '2026-12-02T04:00:00Z';
  const screen = await setup(statusFixture({ runs, updater: { running: false, next_run: next } })).screen;
  await expect
    .element(screen.getByText(/^Last run/))
    .toHaveTextContent(`Last run ${when(runs[1].finished_at)}: failed. Next run ${when(next)}.`);
  await expect.element(screen.getByText('disk full')).toBeVisible();
});

test('each pack’s error is on its own line', async () => {
  const runs = [run({ status: 'failed', error: 'knots: timeout\nropes: disk full' })];
  const screen = await setup(statusFixture({ runs })).screen;
  const error = screen.getByText(/^knots: timeout/);
  await expect.element(error).toBeVisible();
  expect((error.element() as HTMLElement).innerText).toBe('knots: timeout\nropes: disk full');
});

test('a run without a finish time shows when it started', async () => {
  const r = run({ status: 'cancelled', finished_at: undefined });
  const screen = await setup(statusFixture({ runs: [r] })).screen;
  await expect.element(screen.getByText(/^Last run/)).toHaveTextContent(`Last run ${when(r.started_at)}: cancelled.`);
});

test('disk, library and user totals', async () => {
  const versions = [
    versionFixture(),
    versionFixture({ version: 'knots_en_all_2026-08', latest: false, primary: false }),
    versionFixture({ pack: 'knots_maxi', flavour: 'maxi' }),
  ];
  const screen = await setup(statusFixture({ versions, disk: { free_bytes: 25e9, total_bytes: 100e9 } })).screen;
  await expect.element(screen.getByRole('progressbar', { name: 'Disk space used' })).toHaveAttribute('value', '0.75');
  await expect.element(screen.getByText('25.0 GB free of 100.0 GB')).toBeVisible();
  await expect.element(screen.getByText('2 packs, 3 versions')).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Manage packs' })).toHaveAttribute('href', '/settings/library');
  await expect
    .element(screen.getByRole('link', { name: 'Add a pack' }))
    .toHaveAttribute('href', '/settings/library/add');
  await expect.element(screen.getByText('2 users, 3 bookmarks, 4 history entries')).toBeVisible();
});

test('one pack in one version; disk size without free space', async () => {
  const screen = await setup(statusFixture({ disk: { total_bytes: 100e9 } })).screen;
  await expect.element(screen.getByText('1 pack, 1 version')).toBeVisible();
  await expect.element(screen.getByRole('progressbar')).toHaveAttribute('value', '0');
});

test('no runs yet', async () => {
  const screen = await setup(statusFixture()).screen;
  await expect.element(screen.getByText('No runs yet.')).toBeVisible();
  expect(screen.getByRole('table').elements()).toHaveLength(0);
});

test('recent runs with each pack’s outcome', async () => {
  const runs = [
    run({
      id: 2,
      trigger: 'manual',
      status: 'failed',
      detail: {
        packs: [
          { pack: 'knots', outcome: 'installed', pruned: ['knots_2026-08.zim', 'knots_2026-09.zim'] },
          { pack: 'ropes', outcome: 'failed', error: 'timeout' },
          { pack: 'cats', outcome: 'skipped', pruned: [] },
        ],
      },
    }),
    run({ id: 1, status: 'ok', detail: {} }),
    run({ id: 0, status: 'cancelled' }),
  ];
  const screen = await setup(statusFixture({ runs })).screen;
  const rows = screen.getByRole('row');
  const cells = rows.nth(1).getByRole('cell');
  await expect.element(cells.nth(0)).toHaveTextContent(when(runs[0].started_at));
  await expect.element(cells.nth(1)).toHaveTextContent('manual');
  await expect
    .element(cells.nth(3))
    .toHaveTextContent(
      'knots: installed (pruned knots_2026-08.zim, knots_2026-09.zim)ropes: failed – timeoutcats: skipped',
    );
  await expect.element(rows.nth(1).getByText('failed', { exact: true })).toHaveClass('badge bad');
  await expect.element(rows.nth(2).getByText('ok', { exact: true })).toHaveClass('badge good');
  await expect.element(rows.nth(3).getByText('cancelled', { exact: true })).toHaveClass('badge');
  await expect.element(rows.nth(3).getByRole('cell').nth(3)).toHaveTextContent('');
});
