import { expect, test, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { library } from '../lib/collections.svelte';
import { navigate } from '../lib/router.svelte';
import { session } from '../lib/session.svelte';
import { json, mockFetch, pending } from '../test/fetch';
import { articleFixture, collectionFixture, meFixture } from '../test/fixtures';
import Reader from './Reader.svelte';

const bowline = 'GET /api/v1/article/knots_en_all/Bowline';
const check = 'GET /api/me/bookmarks/check';
const record = 'POST /api/me/history';

const versions = [
  collectionFixture(),
  collectionFixture({ id: 'id-08', collection: 'knots_en_all_2026-08', alias: '', latest: false }),
  collectionFixture({ id: 'id-undated', collection: 'knots_en_all', alias: '', latest: false }),
];

/** A response whose body arrives only when finish() is called. */
function slow() {
  let finish!: (body: unknown) => void;
  const stream = new ReadableStream<Uint8Array>({
    start(c) {
      finish = (body) => {
        c.enqueue(new TextEncoder().encode(JSON.stringify(body)));
        c.close();
      };
    },
  });
  return { response: new Response(stream, { headers: { 'Content-Type': 'application/json' } }), finish };
}

async function open(path: string, routes: Record<string, unknown>) {
  const f = mockFetch(routes);
  navigate(path);
  const screen = await render(Reader);
  return { f, screen };
}

test('shows Loading… until the article arrives', async () => {
  const { screen, f } = await open('/wiki/knots_en_all/Bowline', { [bowline]: pending });
  await expect.element(screen.getByText('Loading…')).toBeVisible();
  expect(f.calls[0].url).toBe('/api/v1/article/knots_en_all/Bowline');
  expect(document.title).toBe('Bowline – Lorehouse'); // from the URL, until the article names itself
});

test('a path that isn’t an article loads nothing and says so', async () => {
  for (const path of ['/wiki/', '/wiki/%E0']) {
    const { screen, f } = await open(path, {});
    await expect.element(screen.getByRole('heading', { name: 'Article not found' })).toBeVisible();
    await expect.element(screen.getByText('This address doesn’t name an article.')).toBeVisible();
    await expect.element(screen.getByRole('link', { name: /Search for/ })).not.toBeInTheDocument();
    expect(f.calls).toHaveLength(0);
    screen.unmount();
  }
});

test('renders the article with its contents', async () => {
  library.set([collectionFixture()]);
  const { screen } = await open('/wiki/knots_en_all/Bowline', { [bowline]: articleFixture() });
  await expect.element(screen.getByRole('heading', { level: 1, name: 'Bowline' })).toBeVisible();
  await expect.element(screen.getByRole('heading', { level: 2, name: 'History' })).toBeVisible();
  await expect.element(screen.getByText('Old.')).toBeVisible();
  await expect.element(screen.getByRole('complementary', { name: 'Contents' })).toBeInTheDocument();
  expect(screen.container.querySelector('.version')?.textContent?.replace(/\s+/g, ' ').trim()).toBe('Knots · 2026-10');
  expect(document.title).toBe('Bowline – Lorehouse');
  await expect.element(screen.getByText(/You’re reading the/)).not.toBeInTheDocument();
  await expect.element(screen.getByText(/switch to/)).not.toBeInTheDocument();
});

test('without the library it names the collection from the article, without contents or a date', async () => {
  const article = articleFixture({ version: 'knots_en_all', toc: [] });
  const { screen } = await open('/wiki/knots_en_all/Bowline', { [bowline]: article });
  await expect.element(screen.getByRole('heading', { level: 1, name: 'Bowline' })).toBeVisible();
  expect(screen.container.querySelector('.version')?.textContent?.trim()).toBe('knots_en_all');
  await expect.element(screen.getByRole('complementary', { name: 'Contents' })).not.toBeInTheDocument();
});

test('offers the other installed versions', async () => {
  library.set(versions);
  const { screen } = await open('/wiki/knots_en_all/Bowline', { [bowline]: articleFixture() });
  await expect.element(screen.getByText(/switch to/)).toBeVisible();
  await expect
    .element(screen.getByRole('link', { name: '2026-08' }))
    .toHaveAttribute('href', '/wiki/knots_en_all_2026-08/Bowline');
  await expect
    .element(screen.getByRole('link', { name: 'knots_en_all', exact: true }))
    .toHaveAttribute('href', '/wiki/knots_en_all/Bowline');
  expect(screen.container.querySelector('.version')?.textContent).toContain(', ');
});

test('an old version links to the newest', async () => {
  library.set(versions.slice(0, 2));
  const old = articleFixture({ version: 'knots_en_all_2026-08', collection: 'knots_en_all_2026-08' });
  const { screen } = await open('/wiki/knots_en_all_2026-08/Bowline', {
    'GET /api/v1/article/knots_en_all_2026-08/Bowline': old,
  });
  await expect.element(screen.getByText(/You’re reading the 2026-08 version\./)).toBeVisible();
  await expect
    .element(screen.getByRole('link', { name: 'Open the newest' }))
    .toHaveAttribute('href', '/wiki/knots_en_all/Bowline');
  await expect
    .element(screen.getByRole('link', { name: '2026-10' }))
    .toHaveAttribute('href', '/wiki/knots_en_all/Bowline');
});

test('shows where it was redirected from, and its source and license', async () => {
  const article = articleFixture({
    redirected_from: 'Bowline_knot',
    attribution: 'From Wikipedia',
    source_url: 'https://example.org/Bowline',
    license: { name: 'CC BY-SA', url: 'https://example.org/license' },
  });
  const { screen } = await open('/wiki/knots_en_all/Bowline', { [bowline]: article });
  await expect.element(screen.getByText('Redirected from Bowline knot')).toBeVisible();
  await expect.element(screen.getByText('From Wikipedia')).toBeVisible();
  await expect
    .element(screen.getByRole('link', { name: 'Source' }))
    .toHaveAttribute('href', 'https://example.org/Bowline');
  await expect
    .element(screen.getByRole('link', { name: 'CC BY-SA' }))
    .toHaveAttribute('href', 'https://example.org/license');
});

test('a license without a link is plain text', async () => {
  const article = articleFixture({ license: { name: 'Public domain' } });
  const { screen } = await open('/wiki/knots_en_all/Bowline', { [bowline]: article });
  await expect.element(screen.getByText(/Public domain/)).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Public domain' })).not.toBeInTheDocument();
  await expect.element(screen.getByRole('link', { name: 'Source' })).not.toBeInTheDocument();
});

test('Original view shows kiwix-serve’s page in a sandbox, and back', async () => {
  const article = articleFixture({ version: 'knots en_2026-10', path: 'A/Bowline knot' });
  const { screen } = await open('/wiki/knots_en_all/A/Bowline_knot', {
    'GET /api/v1/article/knots_en_all/A/Bowline_knot': article,
  });
  const toggle = screen.getByRole('button', { name: 'Original view' });
  await expect.element(toggle).toHaveAttribute('aria-pressed', 'false');
  await toggle.click();
  const frame = screen.getByTitle('Original page');
  await expect.element(frame).toHaveAttribute('src', '/kiwix/content/knots%20en_2026-10/A/Bowline%20knot');
  await expect.element(frame).toHaveAttribute('sandbox', 'allow-scripts allow-popups');
  await expect.element(screen.getByText('Old.')).not.toBeInTheDocument();
  const clean = screen.getByRole('button', { name: 'Clean view' });
  await expect.element(clean).toHaveAttribute('aria-pressed', 'true');
  await clean.click();
  await expect.element(frame).not.toBeInTheDocument();
  await expect.element(screen.getByText('Old.')).toBeVisible();
});

test('a collection’s own URL shows its main page', async () => {
  const { screen, f } = await open('/wiki/knots_en_all', {
    'GET /api/v1/article/knots_en_all/': articleFixture({ path: 'Main_Page', title: 'Knots' }),
  });
  await expect.element(screen.getByRole('heading', { level: 1, name: 'Knots' })).toBeVisible();
  expect(f.calls[0].url).toBe('/api/v1/article/knots_en_all/');
});

test('while a main page loads, the collection names it', async () => {
  library.set([collectionFixture()]);
  await open('/wiki/knots_en_all', { 'GET /api/v1/article/knots_en_all/': pending });
  await expect.poll(() => document.title).toBe('Knots – Lorehouse');
});

test('a collection without a main page offers no search', async () => {
  const { screen } = await open('/wiki/knots_en_all', {
    'GET /api/v1/article/knots_en_all/': json({ error: 'knots_en_all has no main page' }, 404),
  });
  await expect.element(screen.getByText('knots_en_all has no main page')).toBeVisible();
  expect(screen.getByRole('link', { name: /Search for/ }).elements()).toHaveLength(0);
});

test('a missing article offers a search for its title', async () => {
  const { screen } = await open('/wiki/knots_en_all/Running_bowline', {
    'GET /api/v1/article/knots_en_all/Running_bowline': json({ error: 'no such article' }, 404),
  });
  await expect.element(screen.getByRole('heading', { name: 'Article not found' })).toBeVisible();
  await expect.element(screen.getByText('no such article')).toBeVisible();
  await expect
    .element(screen.getByRole('link', { name: 'Search for “Running bowline”' }))
    .toHaveAttribute('href', '/search?q=Running+bowline&collection=knots_en_all');
  expect(document.title).toBe('Article not found – Lorehouse');
});

test('says when the content server is starting', async () => {
  const { screen } = await open('/wiki/knots_en_all/Bowline', { [bowline]: json({ error: 'starting' }, 503) });
  await expect.element(screen.getByRole('heading', { name: 'Starting up' })).toBeVisible();
  await expect.element(screen.getByText(/isn’t ready yet/)).toBeVisible();
  expect(document.title).toBe('Lorehouse');
});

test('a failed article can be tried again', async () => {
  const { screen } = await open('/wiki/knots_en_all/Bowline', { [bowline]: json({ error: 'starting' }, 503) });
  const again = screen.getByRole('button', { name: 'Try again' });
  await expect.element(again).toBeVisible();
  mockFetch({ [bowline]: articleFixture() });
  await again.click();
  await expect.element(screen.getByRole('heading', { level: 1, name: 'Bowline' })).toBeVisible();
});

test('other failures say why', async () => {
  const { screen } = await open('/wiki/knots_en_all/Bowline', { [bowline]: json({ error: 'kaboom' }, 500) });
  await expect.element(screen.getByRole('heading', { name: 'Couldn’t load the article' })).toBeVisible();
  await expect.element(screen.getByText('kaboom')).toBeVisible();
});

test('network failures say why', async () => {
  const { screen } = await open('/wiki/knots_en_all/Bowline', { [bowline]: () => Promise.reject('offline') });
  await expect.element(screen.getByRole('heading', { name: 'Couldn’t load the article' })).toBeVisible();
  await expect.element(screen.getByText('offline')).toBeVisible();
});

test('signed out, it offers sign-in instead of bookmarks', async () => {
  session.set(null);
  const { screen, f } = await open('/wiki/knots_en_all/Bowline', { [bowline]: articleFixture() });
  await expect
    .element(screen.getByRole('link', { name: 'Sign in to bookmark' }))
    .toHaveAttribute('href', '/auth/login?rd=%2Fwiki%2Fknots_en_all%2FBowline');
  await expect.element(screen.getByRole('button', { name: /Bookmark/ })).not.toBeInTheDocument();
  expect(f.to('POST', '/api/me/history')).toHaveLength(0);
});

test('while the session is checked, neither sign-in nor bookmarks show', async () => {
  const { screen } = await open('/wiki/knots_en_all/Bowline', { [bowline]: articleFixture() });
  await expect.element(screen.getByRole('heading', { level: 1, name: 'Bowline' })).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Sign in to bookmark' })).not.toBeInTheDocument();
  await expect.element(screen.getByRole('button', { name: /Bookmark/ })).not.toBeInTheDocument();
});

test('signed in, it shows bookmarks and records the visit once', async () => {
  session.set(meFixture());
  const { screen, f } = await open('/wiki/knots_en_all/Bowline', {
    [bowline]: articleFixture(),
    [check]: { bookmarks: null, reading: null },
    [record]: json(null, 204),
  });
  await expect.element(screen.getByRole('button', { name: '☆ Bookmark' })).toBeEnabled();
  await expect.poll(() => f.to('POST', '/api/me/history')).toHaveLength(1);
  expect(f.to('POST', '/api/me/history')[0].body).toEqual({
    collection: 'knots_en_all_2026-10',
    path: 'Bowline',
    title: 'Bowline',
  });
  session.reset();
  await expect.element(screen.getByRole('button', { name: /Bookmark/ })).not.toBeInTheDocument();
  session.set(meFixture());
  await expect.element(screen.getByRole('button', { name: /Bookmark/ })).toBeVisible();
  expect(f.to('POST', '/api/me/history')).toHaveLength(1);
});

test('records the visit once the session is known', async () => {
  const { f } = await open('/wiki/knots_en_all/Bowline', {
    [bowline]: articleFixture(),
    [check]: { bookmarks: null, reading: null },
    [record]: json({ error: 'down' }, 503),
  });
  await expect.poll(() => f.calls).toHaveLength(1);
  session.set(meFixture());
  await expect.poll(() => f.to('POST', '/api/me/history')).toHaveLength(1);
});

test('a bookmark error shows as a banner', async () => {
  session.set(meFixture());
  const { screen } = await open('/wiki/knots_en_all/Bowline', {
    [bowline]: articleFixture(),
    [check]: json({ error: 'down' }, 503),
    [record]: json(null, 204),
  });
  await expect.element(screen.getByRole('alert')).toHaveTextContent('Couldn’t check this article’s bookmarks: down');
});

test('the next article dims the current one until it arrives, then records it too', async () => {
  session.set(meFixture());
  let next: (v: unknown) => void = () => {};
  const { screen, f } = await open('/wiki/knots_en_all/Bowline', {
    [bowline]: articleFixture(),
    'GET /api/v1/article/knots_en_all/Sheet_bend': () => new Promise((r) => (next = r)),
    [check]: { bookmarks: null, reading: null },
    [record]: json(null, 204),
  });
  const bookmark = screen.getByRole('button', { name: /Bookmark/ });
  await expect.element(bookmark).toBeEnabled();
  navigate('/wiki/knots_en_all/Sheet_bend');
  await expect.element(bookmark).toBeDisabled();
  expect(screen.container.querySelector('article.dimmed')).not.toBeNull();
  await expect.element(screen.getByRole('heading', { level: 1, name: 'Bowline' })).toBeVisible();
  next(articleFixture({ path: 'Sheet_bend', title: 'Sheet bend', html: '<p>Two ropes.</p>' }));
  await expect.element(screen.getByRole('heading', { level: 1, name: 'Sheet bend' })).toBeVisible();
  expect(screen.container.querySelector('article.dimmed')).toBeNull();
  await expect
    .poll(() => f.to('POST', '/api/me/history').map((c) => (c.body as { path: string }).path))
    .toEqual(['Bowline', 'Sheet_bend']);
});

test('opening another article drops the last one’s late answer', async () => {
  const late = slow();
  const { screen, f } = await open('/wiki/knots_en_all/Bowline', {
    [bowline]: late.response,
    'GET /api/v1/article/knots_en_all/Clove_hitch': pending,
    'GET /api/v1/article/knots_en_all/Sheet_bend': articleFixture({ path: 'Sheet_bend', title: 'Sheet bend' }),
  });
  await expect.poll(() => f.calls).toHaveLength(1);
  navigate('/wiki/knots_en_all/Clove_hitch');
  await expect.poll(() => f.calls).toHaveLength(2);
  late.finish(articleFixture());
  navigate('/wiki/knots_en_all/Sheet_bend');
  await expect.element(screen.getByRole('heading', { level: 1, name: 'Sheet bend' })).toBeVisible();
  await expect.element(screen.getByRole('heading', { name: 'Couldn’t load the article' })).not.toBeInTheDocument();
  await expect.element(screen.getByRole('heading', { level: 1, name: 'Bowline' })).not.toBeInTheDocument();
});

test('scrolls to the heading in the URL’s hash', async () => {
  const scroll = vi.spyOn(Element.prototype, 'scrollIntoView').mockImplementation(() => {});
  const article = articleFixture({ html: '<p>A knot.</p><h2 id="Early history">Early history</h2>' });
  const { screen } = await open('/wiki/knots_en_all/Bowline#Early%20history', { [bowline]: article });
  await expect.element(screen.getByRole('heading', { level: 2, name: 'Early history' })).toBeVisible();
  await expect.poll(() => scroll.mock.contexts.map((el) => (el as Element).id)).toContain('Early history');
  scroll.mockClear();
  navigate('/wiki/knots_en_all/Bowline#Nowhere');
  navigate('/wiki/knots_en_all/Bowline#Early%20history');
  await expect.poll(() => scroll.mock.contexts.map((el) => (el as Element).id)).toEqual(['Early history']);
});

test('a hash that isn’t valid percent-encoding is looked up as typed', async () => {
  const scroll = vi.spyOn(Element.prototype, 'scrollIntoView').mockImplementation(() => {});
  const article = articleFixture({ html: '<h2 id="100%">100%</h2>' });
  const { screen } = await open('/wiki/knots_en_all/Bowline#100%', { [bowline]: article });
  await expect.element(screen.getByRole('heading', { level: 2, name: '100%' })).toBeVisible();
  await expect.poll(() => scroll.mock.contexts.map((el) => (el as Element).id)).toContain('100%');
});
