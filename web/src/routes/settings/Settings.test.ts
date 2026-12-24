import { beforeEach, expect, test, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { navigate } from '../../lib/router.svelte';
import { json, mockFetch } from '../../test/fetch';
import { resetAdmin } from '../../test/admin';
import { settingsFixture, statusFixture } from '../../test/fixtures';
import Settings from './Settings.svelte';
import { admin } from './state.svelte';

class FakeEventSource extends EventTarget {
  static readonly CLOSED = 2;
  static instances: FakeEventSource[] = [];
  readyState = 0;
  onopen: ((e: Event) => void) | null = null;
  onerror: ((e: Event) => void) | null = null;
  constructor(public url: string) {
    super();
    FakeEventSource.instances.push(this);
  }
  close() {
    this.readyState = FakeEventSource.CLOSED;
  }
}

const routes = {
  'GET /api/admin/status': statusFixture(),
  'GET /api/admin/settings': settingsFixture(),
  'GET /api/admin/catalog/facets': { languages: [], categories: [] },
  'GET /api/admin/catalog': { total: 0, entries: [] },
  'GET /api/admin/logs': { records: [] },
  'GET /api/admin/whoami': {},
  'GET /api/admin/audit': { entries: [] },
};

beforeEach(() => {
  resetAdmin();
  FakeEventSource.instances = [];
  vi.stubGlobal('EventSource', FakeEventSource);
  // The catalog's search timer isn't cleared when it closes; fake timers
  // keep it from firing into the next test.
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
});

async function setup(path: string, over: Record<string, unknown> = {}) {
  navigate(path);
  const f = mockFetch({ ...routes, ...over });
  const screen = await render(Settings);
  return { f, screen };
}

test('opens on the dashboard, loading the status and settings and connecting', async () => {
  const { f, screen } = await setup('/settings');
  await expect.element(screen.getByRole('heading', { name: 'Recent runs' })).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Dashboard' })).toHaveAttribute('aria-current', 'page');
  await expect.element(screen.getByRole('link', { name: 'Logs & audit' })).not.toHaveAttribute('aria-current');
  expect(document.title).toBe('Dashboard – Settings – Lorehouse');
  await expect.poll(() => admin.settings.data).toEqual(settingsFixture());
  expect(f.to('GET', '/api/admin/status')).toHaveLength(1);
  expect(FakeEventSource.instances.map((es) => es.url)).toEqual(['/api/admin/events']);
});

test('shows whether live updates are connected', async () => {
  const { screen } = await setup('/settings');
  await expect.element(screen.getByText('Connecting…')).toHaveAttribute('title', 'Live updates connecting');
  const [es] = FakeEventSource.instances;
  es.onopen?.(new Event('open'));
  await expect.element(screen.getByText('Live', { exact: true })).toHaveAttribute('title', 'Live updates connected');
  es.onerror?.(new Event('error'));
  await expect.element(screen.getByText('Offline')).toHaveAttribute('title', 'Live updates reconnecting');
});

test.each([
  ['/settings/', 'Dashboard', 'heading', 'Recent runs'],
  ['/settings/library', 'Library', 'heading', 'Retention'],
  ['/settings/schedule', 'Schedule & limits', 'spinbutton', /^Bandwidth limit/],
  ['/settings/notifications', 'Notifications', 'textbox', /^Healthchecks.io ping URL/],
  ['/settings/users', 'Users & privacy', 'heading', 'Privacy'],
  ['/settings/mcp', 'MCP', 'checkbox', 'Enabled'],
  ['/settings/logs', 'Logs & audit', 'heading', 'Audit trail'],
] as const)('%s shows the %s page', async (path, label, role, name) => {
  const { screen } = await setup(path);
  await expect.element(screen.getByRole(role, { name })).toBeVisible();
  await expect.element(screen.getByRole('link', { name: label, exact: true })).toHaveAttribute('aria-current', 'page');
  expect(document.title).toBe(`${label} – Settings – Lorehouse`);
});

test('adding a pack is a page of the Library tab', async () => {
  const { screen } = await setup('/settings/library/add');
  await expect.element(screen.getByRole('heading', { name: 'Add a pack' })).toBeVisible();
  await expect
    .element(screen.getByRole('link', { name: 'Library', exact: true }))
    .toHaveAttribute('aria-current', 'page');
  expect(document.title).toBe('Add a pack – Settings – Lorehouse');
});

test('tabs link to their pages, and following one switches the page', async () => {
  const { screen } = await setup('/settings');
  const links = screen.getByRole('navigation', { name: 'Settings' }).getByRole('link');
  expect(links.elements().map((a) => a.getAttribute('href'))).toEqual([
    '/settings',
    '/settings/library',
    '/settings/schedule',
    '/settings/notifications',
    '/settings/users',
    '/settings/mcp',
    '/settings/logs',
  ]);
  navigate('/settings/users');
  await expect.element(screen.getByRole('heading', { name: 'Sessions' })).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Users & privacy' })).toHaveAttribute('aria-current', 'page');
});

test('an unknown page links back to the dashboard', async () => {
  const { screen } = await setup('/settings/nope');
  await expect.element(screen.getByText(/Page not found/)).toBeVisible();
  await expect
    .element(screen.getByRole('link', { name: 'Back to the dashboard' }))
    .toHaveAttribute('href', '/settings');
  const tabs = screen.getByRole('navigation', { name: 'Settings' }).getByRole('link').elements();
  expect(tabs.filter((a) => a.hasAttribute('aria-current'))).toEqual([]);
  expect(document.title).toBe('Settings – Settings – Lorehouse');
});

test('shows a loading failure', async () => {
  const { screen } = await setup('/settings', { 'GET /api/admin/status': json({ error: 'database locked' }, 500) });
  await expect
    .element(screen.getByRole('alert'))
    .toHaveTextContent('Couldn’t load the status: database locked Try again');
  expect(screen.getByText('Loading…').elements()).toHaveLength(0);
});

test('leaving disconnects from the event stream', async () => {
  const { screen } = await setup('/settings');
  const [es] = FakeEventSource.instances;
  expect(es.readyState).toBe(0);
  await screen.unmount();
  expect(es.readyState).toBe(FakeEventSource.CLOSED);
});
