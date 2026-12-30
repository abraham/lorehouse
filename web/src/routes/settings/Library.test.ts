import { beforeEach, expect, test, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { session } from '../../lib/session.svelte';
import { library } from '../../lib/packs.svelte';
import { json, mockFetch, pending, type Call } from '../../test/fetch';
import { resetAdmin } from '../../test/admin';
import { meFixture, packFixture, settingsFixture, statusFixture, versionFixture } from '../../test/fixtures';
import Library from './Library.svelte';
import { admin, when, type InstalledVersion, type Scan, type Settings } from './state.svelte';

beforeEach(() => {
  resetAdmin();
  session.set(meFixture({ is_admin: true }));
});

const latest = versionFixture();
const old = versionFixture({
  version: 'knots_en_all_2026-08',
  file: 'knots en_all_2026-08.zim',
  date: '2026-08-01',
  latest: false,
  primary: false,
  index: 'missing',
  size_bytes: 2_500_000,
  article_count: 12_345,
});
const ropes = versionFixture({
  pack: 'ropes_fr_maxi',
  version: 'ropes_fr_maxi_2026-10',
  file: 'ropes_fr_maxi_2026-10.zim',
  name: 'ropes_fr',
  title: 'Cordes',
  language: 'fra',
  flavour: 'maxi',
  configured: false,
  index: 'building',
});

function setup(versions: InstalledVersion[], routes: Record<string, unknown> = {}) {
  admin.status.set(statusFixture({ versions }));
  admin.settings.set(settingsFixture());
  const f = mockFetch({
    'GET /api/admin/status': statusFixture({ versions }),
    'GET /api/v1/packs': { packs: [] },
    ...routes,
  });
  return { f, screen: render(Library) };
}

test('versions grouped by pack', async () => {
  const screen = await setup([latest, old, ropes]).screen;
  const headings = screen.getByRole('heading', { level: 3 });
  expect(headings.elements().map((h) => h.textContent?.replace(/\s+/g, ' ').trim())).toEqual([
    'Knots eng updated automatically',
    'Cordes fra maxi not updated automatically',
  ]);
  const rows = screen.getByRole('row');
  // A header row per pack.
  expect(rows.elements()).toHaveLength(5);
  const lastHeaders = screen.container.querySelectorAll('thead th:last-child');
  expect([...lastHeaders].map((th) => th.textContent)).toEqual(['Actions', 'Actions']);
  await expect
    .element(rows.nth(1).getByRole('cell').nth(0))
    .toHaveTextContent('2026-10-01 primary latest knots_en_all_2026-10.zim');
  await expect.element(rows.nth(1).getByRole('cell').nth(1)).toHaveTextContent('1.0 MB');
  await expect.element(rows.nth(1).getByRole('cell').nth(3)).toHaveTextContent('ready');
  await expect.element(rows.nth(1).getByText('ready')).toHaveClass('badge good');
  await expect.element(rows.nth(2).getByRole('cell').nth(0)).toHaveTextContent('2026-08-01 knots en_all_2026-08.zim');
  await expect.element(rows.nth(2).getByRole('cell').nth(1)).toHaveTextContent('2.5 MB');
  await expect.element(rows.nth(2).getByRole('cell').nth(2)).toHaveTextContent((12_345).toLocaleString());
  await expect.element(rows.nth(2).getByText('missing')).toHaveClass('badge bad');
  await expect.element(rows.nth(4).getByText('building')).toHaveClass('badge');
});

test('the title index being built shows its progress', async () => {
  const screen = await setup([latest, ropes]).screen;
  admin.index = { version: ropes.version, progress: 0.426 };
  await expect.element(screen.getByText('building 43%')).toBeVisible();
});

test('the latest version of a pack that’s kept up to date can’t be deleted', async () => {
  const screen = await setup([latest, old, ropes]).screen;
  const rows = screen.getByRole('row');
  expect(rows.nth(1).getByRole('button', { name: 'Delete' }).elements()).toHaveLength(0);
  await expect.element(rows.nth(2).getByRole('button', { name: 'Delete' })).toBeVisible();
  await expect.element(rows.nth(4).getByRole('button', { name: 'Delete' })).toBeVisible();
});

test('pinning changes the primary edition, here and for readers', async () => {
  const file = encodeURIComponent(old.file);
  let pinned = false;
  const now = () => [
    { ...latest, primary: !pinned },
    { ...old, primary: pinned, pinned },
  ];
  const { f, screen } = setup(now(), {
    [`POST /api/admin/versions/${file}/pin`]: () => ((pinned = true), json({ pinned })),
    [`POST /api/admin/versions/${file}/unpin`]: () => ((pinned = false), json({ pinned })),
    'GET /api/admin/status': () => statusFixture({ versions: now() }),
    'GET /api/v1/packs': () => ({ packs: [packFixture({ version: pinned ? old.version : latest.version })] }),
  });
  const s = await screen;
  const row = s.getByRole('row').nth(2);
  await row.getByRole('button', { name: 'Pin' }).click();
  await expect.element(s.getByRole('status')).toHaveTextContent('Pinned. Users now see knots_en_all_2026-08.');
  expect(f.to('POST', `/api/admin/versions/${file}/pin`)[0].headers['x-csrf-token']).toBe('csrf-1');
  await expect.element(row.getByRole('cell').first()).toHaveTextContent(`2026-08-01 primary pinned ${old.file}`);
  await expect.poll(() => library.data?.[0].version).toBe('knots_en_all_2026-08');
  await row.getByRole('button', { name: 'Unpin' }).click();
  await expect.element(s.getByRole('status')).toHaveTextContent('Unpinned knots_en_all_2026-08.');
  await expect
    .element(s.getByRole('row').nth(1).getByRole('cell').first())
    .toHaveTextContent(`2026-10-01 primary latest ${latest.file}`);
});

const scanRoute = 'POST /api/admin/library/scan';
const scanResult = (over: Partial<Scan> = {}): Scan => ({ added: [], replaced: [], removed: [], skipped: [], ...over });

test('scanning lists new files, and says why others weren’t added', async () => {
  const mine = versionFixture({ ...ropes, title: 'Mine', file: 'mine.zim', modified: '2026-12-29T10:00:00Z' });
  const { screen } = setup([latest], {
    [scanRoute]: scanResult({
      added: ['mine.zim'],
      removed: ['gone.zim'],
      skipped: [{ file: 'half.zim', reason: 'It’s incomplete.' }],
    }),
    'GET /api/admin/status': statusFixture({ versions: [latest, mine] }),
    'GET /api/v1/packs': { packs: [packFixture({ title: 'Mine' })] },
  });
  const s = await screen;
  await s.getByRole('button', { name: 'Scan for new files' }).click();
  await expect.element(s.getByRole('status')).toHaveTextContent('Files: 1 added, 1 removed, 1 skipped.');
  await expect
    .element(s.getByRole('region', { name: 'Files skipped' }).getByRole('listitem'))
    .toHaveTextContent('half.zim: It’s incomplete.');
  await expect.element(s.getByText(`File modified ${when(mine.modified)}`)).toBeVisible();
  await expect.poll(() => library.data?.[0].title).toBe('Mine');
  expect(s.getByText(/belongs to a pack/).elements()).toHaveLength(0);

  mockFetch({
    [scanRoute]: scanResult(),
    'GET /api/admin/status': statusFixture({ versions: [latest, mine] }),
    'GET /api/v1/packs': { packs: [] },
  });
  await s.getByRole('button', { name: 'Scan for new files' }).click();
  await expect.element(s.getByRole('status')).toHaveTextContent('No new files found.');
  await expect.element(s.getByRole('region', { name: 'Files skipped' })).not.toBeInTheDocument();
});

test('a scanned file that updates can prune comes with a warning, until it’s pinned', async () => {
  const { screen } = setup([latest, old], { [scanRoute]: scanResult({ replaced: [old.file] }) });
  const s = await screen;
  await s.getByRole('button', { name: 'Scan for new files' }).click();
  const warning = s.getByText(/belongs to a pack/);
  await expect
    .element(warning)
    .toHaveTextContent(
      `${old.file} belongs to a pack that’s updated automatically, so an update can delete it. Pin it to keep it.`,
    );
  admin.status.set(statusFixture({ versions: [latest, { ...old, pinned: true }] }));
  await expect.element(warning).not.toBeInTheDocument();
});

test('a scan refused while a pack is installed says so', async () => {
  const { screen } = setup([latest], { [scanRoute]: json({ error: 'a pack is being installed' }, 409) });
  const s = await screen;
  await s.getByRole('button', { name: 'Scan for new files' }).click();
  await expect.element(s.getByRole('alert')).toHaveTextContent('a pack is being installed');
});

test('rebuilding the title index', async () => {
  const route = `POST /api/admin/index/${encodeURIComponent(old.file)}/rebuild`;
  const { f, screen } = setup([old], { [route]: json(null, 202) });
  const s = await screen;
  await s.getByRole('button', { name: 'Rebuild index' }).click();
  await expect.element(s.getByRole('status')).toHaveTextContent('Rebuilding the title index.');
  expect(f.to('POST', `/api/admin/index/${encodeURIComponent(old.file)}/rebuild`)).toHaveLength(1);
});

test('deleting a version asks first', async () => {
  const confirm = vi.fn(() => false);
  vi.stubGlobal('confirm', confirm);
  const path = `/api/admin/versions/${encodeURIComponent(old.file)}`;
  const { f, screen } = setup([latest, old], { [`DELETE ${path}`]: json(null, 204) });
  const s = await screen;
  const del = s.getByRole('button', { name: 'Delete' });
  await del.click();
  expect(confirm).toHaveBeenCalledWith(`Delete ${old.file}? Users don’t see this version.`);
  expect(f.to('DELETE', path)).toHaveLength(0);
  confirm.mockReturnValue(true);
  await del.click();
  await expect.element(s.getByRole('status')).toHaveTextContent(`Deleted ${old.file}.`);
  expect(f.to('DELETE', path)).toHaveLength(1);
});

test('deleting what users see says what they get instead', async () => {
  const confirm = vi.fn(() => false);
  vi.stubGlobal('confirm', confirm);
  const s = await setup([{ ...latest, primary: false }, { ...old, primary: true, pinned: true }, ropes]).screen;
  const del = s.getByRole('button', { name: 'Delete' });
  await del.nth(0).click();
  expect(confirm).toHaveBeenLastCalledWith(
    `Delete ${old.file}? Users see this version now; they’ll get the latest of the others.`,
  );
  await del.nth(1).click();
  expect(confirm).toHaveBeenLastCalledWith(`Delete ${ropes.file}? It’s the only version, so users lose Cordes.`);
});

test('stopping a pack’s updates asks first, and keeps the other packs', async () => {
  const confirm = vi.fn(() => false);
  vi.stubGlobal('confirm', confirm);
  const { f, screen } = setup([latest, ropes], {
    'PUT /api/admin/settings': (call: Call) => settingsFixture(call.body as Partial<Settings>),
  });
  const other = { name: 'knots_en_all', flavour: 'nopic' };
  admin.settings.set(settingsFixture({ packs: [{ name: 'knots_en_all', flavour: '' }, other] }));
  const s = await screen;
  const stop = s.getByRole('button', { name: 'Stop updating' });
  expect(stop.elements()).toHaveLength(1); // not for a pack that isn’t updated
  await stop.click();
  expect(confirm).toHaveBeenCalledWith('Stop updating Knots? Installed versions stay until you delete them.');
  expect(f.to('PUT', '/api/admin/settings')).toHaveLength(0);
  confirm.mockReturnValue(true);
  await stop.click();
  await expect.element(s.getByRole('status')).toHaveTextContent('Knots won’t be updated any more.');
  expect(f.to('PUT', '/api/admin/settings')[0].body).toEqual({ packs: [other] });
});

test('updates can’t be stopped until the settings load', async () => {
  const { screen } = setup([latest]);
  admin.settings.reset();
  await expect.element((await screen).getByRole('button', { name: 'Stop updating' })).toBeDisabled();
});

test('a pack waiting for its first download is listed, and can be removed', async () => {
  vi.stubGlobal('confirm', () => true);
  const { f, screen } = setup([ropes], {
    'PUT /api/admin/settings': (call: Call) => settingsFixture(call.body as Partial<Settings>),
  });
  const s = await screen; // the settings have knots_en_all, which isn’t installed
  await expect.element(s.getByRole('heading', { name: 'knots_en_all' })).toBeVisible();
  await expect.element(s.getByText(/Not downloaded yet/)).toBeVisible();
  await s.getByRole('button', { name: 'Remove' }).click();
  await expect.element(s.getByRole('status')).toHaveTextContent('knots_en_all removed.');
  expect(f.to('PUT', '/api/admin/settings')[0].body).toEqual({ packs: [] });
  await expect.element(s.getByText(/Not downloaded yet/)).not.toBeInTheDocument();
});

test('deleting during an update says why it can’t, without asking', async () => {
  const confirm = vi.fn(() => true);
  vi.stubGlobal('confirm', confirm);
  const { f, screen } = setup([latest, old]);
  admin.status.data!.updater = { running: true };
  const s = await screen;
  await s.getByRole('button', { name: 'Delete' }).click();
  await expect
    .element(s.getByRole('alert'))
    .toHaveTextContent(`Can’t delete ${old.file} while an update is running. Try again when it’s done.`);
  expect(confirm).not.toHaveBeenCalled();
  expect(f.calls).toHaveLength(0);
});

test('a refused delete far down the list shows why in view', async () => {
  vi.stubGlobal('confirm', () => true);
  const many = Array.from({ length: 40 }, (_, i) =>
    versionFixture({ pack: `p${i}`, version: `p${i}`, file: `p${i}.zim`, name: `p${i}`, configured: false }),
  );
  const error = "an update is running; try again when it's done";
  const { screen } = setup(many, { 'DELETE /api/admin/versions/p20.zim': json({ error }, 409) });
  const s = await screen;
  await s.getByRole('button', { name: 'Delete' }).nth(20).click();
  const alert = s.getByRole('alert');
  await expect.element(alert).toHaveTextContent(error);
  const { top, bottom } = alert.element().getBoundingClientRect();
  expect(top).toBeGreaterThanOrEqual(0);
  expect(bottom).toBeLessThanOrEqual(innerHeight);
});

test('a failed action shows why', async () => {
  const { f, screen } = setup([latest], {
    [`POST /api/admin/versions/${latest.file}/pin`]: json({ error: 'not found' }, 404),
  });
  const s = await screen;
  await s.getByRole('button', { name: 'Pin' }).click();
  await expect.element(s.getByRole('alert')).toHaveTextContent('not found');
  expect(f.to('GET', '/api/admin/status')).toHaveLength(0);
});

test('a failure that isn’t an Error, cleared by the next action', async () => {
  const { screen } = setup([latest], {
    [`POST /api/admin/versions/${latest.file}/pin`]: () => {
      throw 'offline';
    },
  });
  const s = await screen;
  await s.getByRole('button', { name: 'Pin' }).click();
  await expect.element(s.getByRole('alert')).toHaveTextContent('offline');
  mockFetch({ [`POST /api/admin/index/${latest.file}/rebuild`]: pending });
  await s.getByRole('button', { name: 'Rebuild index' }).click();
  await expect.element(s.getByRole('alert')).not.toBeInTheDocument();
});

test('no packs yet', async () => {
  const { screen } = setup([]);
  admin.settings.set(settingsFixture({ packs: [] }));
  const s = await screen;
  await expect.element(s.getByText(/^No packs yet/)).toBeVisible();
  await expect.element(s.getByRole('link', { name: 'Add pack' })).toHaveAttribute('href', '/settings/library/add');
});

test('loading isn’t an empty library, and a failure says so', async () => {
  mockFetch();
  const screen = await render(Library);
  await expect.element(screen.getByText('Loading…').first()).toBeVisible();
  await expect.element(screen.getByText(/^No packs yet/)).not.toBeInTheDocument();
  expect(screen.getByRole('spinbutton').elements()).toHaveLength(0);
  admin.status.fail(new Error('down'));
  await expect.element(screen.getByRole('alert')).toHaveTextContent('Couldn’t load the library: down Try again');
  await expect.element(screen.getByText(/^No packs yet/)).not.toBeInTheDocument();
});

test('saving how many versions to keep', async () => {
  const { f, screen } = setup([latest], { 'PUT /api/admin/settings': settingsFixture({ keep: 1 }) });
  const s = await screen;
  const keep = s.getByRole('spinbutton', { name: 'Versions to keep per pack' });
  await expect.element(keep).toHaveValue(2);
  await keep.fill('1');
  await s.getByRole('button', { name: 'Save' }).click();
  await expect.element(s.getByRole('status')).toHaveTextContent('Keeping 1 version per pack from the next update.');
  expect(f.to('PUT', '/api/admin/settings')[0].body).toEqual({ keep: 1 });
  expect(admin.settings.data?.keep).toBe(1);
  await expect.poll(() => f.to('GET', '/api/admin/status')).toHaveLength(1);

  const again = mockFetch({
    'PUT /api/admin/settings': settingsFixture({ keep: 5 }),
    'GET /api/admin/status': statusFixture({ versions: [] }),
  });
  await keep.fill('5');
  await s.getByRole('button', { name: 'Save' }).click();
  await expect.element(s.getByRole('status')).toHaveTextContent('Keeping 5 versions per pack from the next update.');
  await expect.poll(() => again.to('GET', '/api/admin/status')).toHaveLength(1);
  await expect.poll(() => admin.status.data?.versions).toEqual([]);
});

test('a refused retention shows why and keeps the edit', async () => {
  const { screen } = setup([latest], { 'PUT /api/admin/settings': json({ error: 'keep must be at least 1' }, 400) });
  const s = await screen;
  const keep = s.getByRole('spinbutton', { name: 'Versions to keep per pack' });
  await keep.fill('7');
  await s.getByRole('button', { name: 'Save' }).click();
  await expect.element(s.getByRole('alert')).toHaveTextContent('keep must be at least 1');
  await expect.element(keep).toHaveValue(7);
});
