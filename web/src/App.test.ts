import { afterEach, expect, test, vi } from 'vitest';
import { userEvent } from 'vitest/browser';
import { render } from 'vitest-browser-svelte';
import App from './App.svelte';
import { prefs } from './lib/prefs.svelte';
import { announcer, navigate, route } from './lib/router.svelte';
import { session } from './lib/session.svelte';
import { mockFetch } from './test/fetch';
import { articleFixture, meFixture, settingsFixture, statusFixture } from './test/fixtures';

const links: HTMLAnchorElement[] = [];
afterEach(() => {
  links.splice(0).forEach((a) => a.remove());
});

function signIn() {
  Object.assign(session, { status: 'signed-in', me: meFixture() });
}

async function open(path: string, routes: Record<string, unknown> = {}) {
  navigate(path);
  const f = mockFetch(routes);
  const screen = await render(App);
  return { f, screen };
}

function link(href: string, attrs: Record<string, string> = {}) {
  const a = document.createElement('a');
  a.href = href;
  a.textContent = href;
  for (const [k, v] of Object.entries(attrs)) a.setAttribute(k, v);
  document.body.append(a);
  links.push(a);
  return a;
}

/**
 * Clicks a link and reports whether the app routed it (prevented the page
 * load). Links it leaves alone are stopped at the window, so the test frame
 * never navigates away.
 */
function click(target: Element, init: MouseEventInit = {}, { allow = false } = {}): boolean {
  let routed = false;
  const stop = (event: Event) => {
    routed = event.defaultPrevented;
    if (!allow) event.preventDefault();
  };
  window.addEventListener('click', stop);
  target.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, button: 0, ...init }));
  window.removeEventListener('click', stop);
  return routed;
}

class FakeEventSource {
  static CLOSED = 2;
  readyState = 0;
  onopen = null;
  onerror = null;
  addEventListener() {}
  close() {}
}

const adminRoutes = { 'GET /api/admin/status': statusFixture(), 'GET /api/admin/settings': settingsFixture() };

// A page's chunk is imported once per test file, so here My library is
// tested failing and Settings loading; App.chunks.test.ts does the reverse.
test('a page that fails to load offers a reload', async () => {
  vi.doMock('./routes/me/MyLibrary.svelte', () => {
    throw new Error('chunk gone');
  });
  signIn();
  const { screen } = await open('/me');
  await expect.element(screen.getByRole('alert')).toMatchTextContent(/^This page didn’t load.*error when mocking/);
  await expect.element(screen.getByRole('button', { name: 'Reload' })).toBeVisible();
});

test('every page ends with links to the API page and the project on GitHub', async () => {
  const { screen } = await open('/collections');
  const footer = screen.getByRole('contentinfo');
  await expect
    .element(footer.getByRole('link', { name: 'Abraham Williams' }))
    .toHaveAttribute('href', 'https://abrah.am');
  await expect
    .element(footer.getByRole('link', { name: 'Source on GitHub' }))
    .toHaveAttribute('href', 'https://github.com/abraham/lorehouse');
  await expect
    .element(footer.getByRole('link', { name: 'MIT license' }))
    .toHaveAttribute('href', 'https://github.com/abraham/lorehouse/blob/main/LICENSE');
  const api = footer.getByRole('link', { name: 'API' });
  await expect.element(api).toHaveAttribute('href', '/developers');
  expect(click(api.element())).toBe(true);
  await expect.element(screen.getByRole('heading', { name: 'API', level: 1 })).toBeVisible();
  expect(document.title).toBe('API – Lorehouse');
});

test('the home page, without a search box in the header', async () => {
  const { screen } = await open('/');
  await expect.element(screen.getByRole('heading', { name: 'Lorehouse', level: 1 })).toBeVisible();
  expect(screen.getByRole('combobox', { name: 'Search' }).elements()).toHaveLength(1);
});

test('search, with the query in the header', async () => {
  const { screen } = await open('/search?q=knots');
  await expect.element(screen.getByRole('heading', { name: 'Results for “knots”' })).toBeVisible();
  await expect.element(screen.getByRole('combobox', { name: 'Search' })).toHaveValue('knots');
});

test('the collections page', async () => {
  const { screen } = await open('/collections');
  await expect.element(screen.getByRole('heading', { name: 'Collections', level: 1 })).toBeVisible();
  expect(document.title).toBe('Collections – Lorehouse');
});

test('the reader', async () => {
  const { screen } = await open('/wiki/knots_en_all/Bowline', {
    'GET /api/v1/article/knots_en_all/Bowline': articleFixture(),
  });
  await expect.element(screen.getByRole('heading', { name: 'Bowline', level: 1 })).toBeVisible();
  await expect.element(screen.getByRole('combobox', { name: 'Search' })).toHaveValue('');
});

test('unknown pages', async () => {
  const { screen } = await open('/nowhere');
  await expect.element(screen.getByRole('heading', { name: 'Page not found' })).toBeVisible();
});

test('settings load on demand, and route their own links', async () => {
  vi.stubGlobal('EventSource', FakeEventSource);
  const { screen } = await open('/settings', adminRoutes);
  await expect.element(screen.getByRole('heading', { name: 'Settings', level: 1 })).toBeVisible();
  const tab = screen.getByRole('link', { name: 'MCP' });
  expect(click(tab.element())).toBe(true);
  expect(route.path).toBe('/settings/mcp');
  await expect.element(tab).toHaveAttribute('aria-current', 'page');
});

test('applies the display preferences', async () => {
  await open('/');
  const root = document.documentElement;
  expect(root.style.getPropertyValue('--reader-size')).toBe('18px');
  prefs.theme = 'dark';
  prefs.width = 'wide';
  await expect.poll(() => root.dataset.theme).toBe('dark');
  expect(root.style.getPropertyValue('--reader-width')).toBe('62rem');
  prefs.font_size = 20;
  await expect.poll(() => root.style.getPropertyValue('--reader-size')).toBe('20px');
});

test('routes links to the app’s public pages', async () => {
  const { screen } = await open('/');
  expect(click(link('/search?q=reef#top'))).toBe(true);
  expect(route).toMatchObject({ path: '/search', search: '?q=reef', hash: '#top' });
  expect(click(link('/wiki/knots_en_all/Reef'))).toBe(true);
  expect(route.path).toBe('/wiki/knots_en_all/Reef');
  await expect.element(screen.getByRole('combobox', { name: 'Search' })).toHaveValue('');
  expect(click(link('/'))).toBe(true);
  expect(route.path).toBe('/');
  expect(click(link('/collections'))).toBe(true);
  expect(route.path).toBe('/collections');
});

test('/me is routed only when signed in', async () => {
  await open('/');
  session.status = 'signed-out';
  expect(click(link('/me/history'))).toBe(false);
  expect(route.path).toBe('/');
  signIn();
  expect(click(link('/me'))).toBe(true);
  expect(route.path).toBe('/me');
});

test('leaves other links to the browser', async () => {
  await open('/');
  const cases: [HTMLAnchorElement, MouseEventInit?][] = [
    [link('/settings')], // a first load checks the admin session
    [link('/api/v1/collections')],
    [link('https://example.com/wiki/a/b')],
    [link('/search?q=a', { target: '_blank' })],
    [link('/search?q=a', { download: '' })],
    [link('/search?q=a'), { button: 1 }],
    [link('/search?q=a'), { metaKey: true }],
    [link('/search?q=a'), { ctrlKey: true }],
    [link('/search?q=a'), { shiftKey: true }],
    [link('/search?q=a'), { altKey: true }],
  ];
  for (const [a, init] of cases) expect(click(a, init), a.outerHTML + JSON.stringify(init)).toBe(false);
  const handled = link('/search?q=a');
  handled.addEventListener('click', (e) => e.preventDefault());
  click(handled);
  click(document.body);
  expect(route.path).toBe('/');
});

test('a link to a heading on this page lets the browser scroll', async () => {
  await open('/');
  expect(click(link('/#top'), {}, { allow: true })).toBe(false);
  await expect.poll(() => route.hash).toBe('#top');
  expect(route.path).toBe('/');
});

test('follows back, forward and hash changes', async () => {
  const { screen } = await open('/');
  history.pushState(null, '', '/nowhere');
  window.dispatchEvent(new PopStateEvent('popstate'));
  await expect.element(screen.getByRole('heading', { name: 'Page not found' })).toBeVisible();
  history.replaceState(null, '', '/nowhere#x');
  window.dispatchEvent(new HashChangeEvent('hashchange'));
  expect(route.hash).toBe('#x');
});

const hover = (target: EventTarget) => target.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));

test('prefetches an article once the pointer rests on its link', async () => {
  const { f } = await open('/', {
    'GET /api/v1/article/knots_en_all/Reef': articleFixture(),
    'GET /api/v1/article/knots_en_all/Hitch': articleFixture(),
  });
  const passing = link('/wiki/knots_en_all/Hitch');
  const resting = link('/wiki/knots_en_all/Reef');
  const inside = resting.appendChild(document.createElement('span'));
  inside.textContent = ' (knot)';
  // Park the real pointer on the link first: the browser's own mouseover
  // events (when the page changes under it) then agree with the test's.
  await userEvent.hover(resting);
  hover(passing);
  hover(resting);
  hover(inside);
  await expect.poll(() => f.calls.length).toBe(1);
  await wait(150); // room for a stray second prefetch
  expect(f.calls.map((c) => [c.url, c.headers.purpose])).toEqual([['/api/v1/article/knots_en_all/Reef', 'prefetch']]);
});

test('prefetches nothing but articles on this site', async () => {
  const { f } = await open('/');
  hover(link('/search?q=a'));
  hover(link('https://example.com/wiki/knots_en_all/Reef'));
  hover(document.body);
  hover(document);
  await wait(150);
  expect(f.calls.map((c) => c.url)).toEqual([]);
});

test('the skip link focuses the page without changing the URL', async () => {
  const { screen } = await open('/collections');
  const skip = screen.getByRole('link', { name: 'Skip to content' });
  (skip.element() as HTMLAnchorElement).click();
  expect(document.activeElement).toBe(screen.container.querySelector('main'));
  expect(location.hash).toBe('');
});

test('following a link focuses the new page and announces its title', async () => {
  const { screen } = await open('/collections');
  await screen.getByRole('link', { name: 'API' }).click();
  await expect.element(screen.getByRole('heading', { level: 1, name: 'API' })).toBeVisible();
  await expect.poll(() => document.activeElement).toBe(screen.container.querySelector('main'));
  expect(announcer.text).toBe('API – Lorehouse');
  await screen.getByRole('link', { name: 'Lorehouse', exact: true }).click();
  await expect.element(screen.getByRole('combobox', { name: 'Search' })).toHaveFocus();
  await expect.poll(() => announcer.text).toBe('Lorehouse');
});

test('a page that throws shows an error, and recovers on Try again or another page', async () => {
  vi.spyOn(console, 'error').mockImplementation(() => {});
  let calls = 0;
  const { screen } = await open('/wiki/knots_en_all/Bowline', {
    // Missing its contents list, the first answer breaks the reader's render.
    'GET /api/v1/article/knots_en_all/Bowline': () =>
      calls++ ? articleFixture() : { ...articleFixture(), toc: undefined },
    'GET /api/v1/article/knots_en_all/Broken': { ...articleFixture(), toc: undefined },
  });
  const failed = screen.getByRole('alert');
  await expect.element(failed).toMatchTextContent(/Something went wrong/);
  await expect.element(screen.getByRole('link', { name: 'Collections' })).toBeVisible(); // the header stays
  await screen.getByRole('button', { name: 'Try again' }).click();
  await expect.element(screen.getByRole('heading', { level: 1, name: 'Bowline' })).toBeVisible();

  navigate('/wiki/knots_en_all/Broken');
  await expect.element(failed).toBeVisible();
  navigate('/collections');
  await expect.element(screen.getByRole('heading', { level: 1, name: 'Collections' })).toBeVisible();
});
