import { beforeEach, expect, test, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { session } from '../../lib/session.svelte';
import { json, mockFetch, pending } from '../../test/fetch';
import { resetAdmin } from '../../test/admin';
import { adminCollectionFixture, meFixture, settingsFixture, statusFixture } from '../../test/fixtures';
import Library from './Library.svelte';
import { admin, type AdminCollection } from './state.svelte';

beforeEach(() => {
  resetAdmin();
  session.set(meFixture({ is_admin: true }));
});

const latest = adminCollectionFixture();
const old = adminCollectionFixture({
  collection: 'knots_en_all_2026-08',
  file: 'knots en_all_2026-08.zim',
  date: '2026-08-01',
  latest: false,
  pinned: true,
  index: 'missing',
  size_bytes: 2_500_000,
  article_count: 12_345,
});
const ropes = adminCollectionFixture({
  collection: 'ropes_fr_maxi_2026-10',
  file: 'ropes_fr_maxi_2026-10.zim',
  name: 'ropes_fr',
  title: 'Cordes',
  language: 'fra',
  flavour: 'maxi',
  configured: false,
  index: 'building',
});

function setup(collections: AdminCollection[], routes: Record<string, unknown> = {}) {
  admin.status.set(statusFixture({ collections }));
  admin.settings.set(settingsFixture());
  const f = mockFetch({ 'GET /api/admin/status': statusFixture({ collections }), ...routes });
  return { f, screen: render(Library) };
}

test('versions grouped by pack', async () => {
  const screen = await setup([latest, old, ropes]).screen;
  const sections = screen.getByRole('heading', { level: 2 });
  expect(sections.elements().map((h) => h.textContent?.replace(/\s+/g, ' ').trim())).toEqual([
    'Retention',
    'Knots eng updated automatically',
    'Cordes fra maxi',
  ]);
  const rows = screen.getByRole('row');
  // A header row per pack.
  expect(rows.elements()).toHaveLength(5);
  const lastHeaders = screen.container.querySelectorAll('thead th:last-child');
  expect([...lastHeaders].map((th) => th.textContent)).toEqual(['Actions', 'Actions']);
  await expect
    .element(rows.nth(1).getByRole('cell').nth(0))
    .toHaveTextContent('2026-10-01 newest knots_en_all_2026-10.zim');
  await expect.element(rows.nth(1).getByRole('cell').nth(1)).toHaveTextContent('1.0 MB');
  await expect.element(rows.nth(1).getByRole('cell').nth(3)).toHaveTextContent('ready');
  await expect.element(rows.nth(1).getByText('ready')).toHaveClass('badge good');
  await expect
    .element(rows.nth(2).getByRole('cell').nth(0))
    .toHaveTextContent('2026-08-01 pinned knots en_all_2026-08.zim');
  await expect.element(rows.nth(2).getByRole('cell').nth(1)).toHaveTextContent('2.5 MB');
  await expect.element(rows.nth(2).getByRole('cell').nth(2)).toHaveTextContent((12_345).toLocaleString());
  await expect.element(rows.nth(2).getByText('missing')).toHaveClass('badge bad');
  await expect.element(rows.nth(4).getByText('building')).toHaveClass('badge');
});

test('the title index being built shows its progress', async () => {
  const screen = await setup([latest, ropes]).screen;
  admin.index = { collection: ropes.collection, progress: 0.426 };
  await expect.element(screen.getByText('building 43%')).toBeVisible();
});

test('the newest version of a configured pack can’t be deleted', async () => {
  const screen = await setup([latest, old, ropes]).screen;
  const rows = screen.getByRole('row');
  expect(rows.nth(1).getByRole('button', { name: 'Delete' }).elements()).toHaveLength(0);
  await expect.element(rows.nth(2).getByRole('button', { name: 'Delete' })).toBeVisible();
  await expect.element(rows.nth(4).getByRole('button', { name: 'Delete' })).toBeVisible();
});

test('pinning and unpinning', async () => {
  const pin = `POST /api/admin/versions/${latest.file}/pin`;
  const unpin = `POST /api/admin/versions/${encodeURIComponent(old.file)}/unpin`;
  const { f, screen } = setup([latest, old], { [pin]: json(null, 204), [unpin]: json(null, 204) });
  const s = await screen;
  const rows = s.getByRole('row');
  await rows.nth(1).getByRole('button', { name: 'Pin' }).click();
  await expect.element(s.getByRole('status')).toHaveTextContent('Pinned.');
  expect(f.to('POST', `/api/admin/versions/${latest.file}/pin`)[0].headers['x-csrf-token']).toBe('csrf-1');
  await expect.poll(() => f.to('GET', '/api/admin/status')).toHaveLength(1);
  await rows.nth(2).getByRole('button', { name: 'Unpin' }).click();
  await expect.element(s.getByRole('status')).toHaveTextContent('Unpinned.');
  expect(f.to('POST', `/api/admin/versions/${encodeURIComponent(old.file)}/unpin`)).toHaveLength(1);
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
  expect(confirm).toHaveBeenCalledWith(`Delete ${old.file}? Bookmarks to it open the newest version instead.`);
  expect(f.to('DELETE', path)).toHaveLength(0);
  confirm.mockReturnValue(true);
  await del.click();
  await expect.element(s.getByRole('status')).toHaveTextContent(`Deleted ${old.file}.`);
  expect(f.to('DELETE', path)).toHaveLength(1);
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
    adminCollectionFixture({ collection: `p${i}`, file: `p${i}.zim`, name: `p${i}`, configured: false }),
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

test('no collections yet', async () => {
  const screen = await setup([]).screen;
  await expect.element(screen.getByText(/No collections are installed/)).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Add a pack' })).toHaveAttribute('href', '/settings/packs');
});

test('loading isn’t an empty library, and a failure says so', async () => {
  mockFetch();
  const screen = await render(Library);
  await expect.element(screen.getByText('Loading…').first()).toBeVisible();
  await expect.element(screen.getByText(/No collections are installed/)).not.toBeInTheDocument();
  expect(screen.getByRole('spinbutton').elements()).toHaveLength(0);
  admin.status.fail(new Error('down'));
  await expect.element(screen.getByRole('alert')).toHaveTextContent('Couldn’t load the library: down Try again');
  await expect.element(screen.getByText(/No collections are installed/)).not.toBeInTheDocument();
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

  mockFetch({ 'PUT /api/admin/settings': settingsFixture({ keep: 5 }), 'GET /api/admin/status': admin.status });
  await keep.fill('5');
  await s.getByRole('button', { name: 'Save' }).click();
  await expect.element(s.getByRole('status')).toHaveTextContent('Keeping 5 versions per pack from the next update.');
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
