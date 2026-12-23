import { expect, test } from 'vitest';
import { userEvent } from 'vitest/browser';
import { render } from 'vitest-browser-svelte';
import { library } from '../lib/collections.svelte';
import { prefs } from '../lib/prefs.svelte';
import { navigate, route } from '../lib/router.svelte';
import type { SearchHit } from '../lib/types';
import { json, mockFetch, pending } from '../test/fetch';
import { collectionFixture } from '../test/fixtures';
import Search from './Search.svelte';

const hit = (n: number, over: Partial<SearchHit> = {}): SearchHit => ({
  collection: 'knots_en_all',
  title: `Knot ${n}`,
  path: `Knot_${n}`,
  snippet: `The <b>knot</b> number ${n}`,
  word_count: 100 + n,
  url: `/wiki/knots_en_all/Knot_${n}`,
  ...over,
});

const results = (hits: SearchHit[], total = hits.length) => ({
  query: 'knot',
  total,
  start: 0,
  count: hits.length,
  results: hits,
});

const search = 'GET /api/v1/search';

function loadLibrary() {
  library.set([
    collectionFixture(),
    collectionFixture({ id: 'id-old', collection: 'knots_en_all_2026-08', alias: '', latest: false }),
    collectionFixture({
      id: 'id-sail',
      collection: 'sail_en_all_maxi_2026-09',
      alias: 'sail_en_all_maxi',
      name: 'sail_en_all',
      title: 'Sail',
      flavour: 'maxi',
      article_count: 500,
    }),
  ]);
}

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

test('without a query it asks for one', async () => {
  const f = mockFetch();
  navigate('/search');
  const screen = await render(Search);
  await expect.element(screen.getByRole('heading', { name: 'Search' })).toBeVisible();
  await expect.element(screen.getByText('Type in the search box above.')).toBeVisible();
  await expect.element(screen.getByRole('combobox', { name: 'Collection to search' })).not.toBeInTheDocument();
  expect(document.title).toBe('Search – Lorehouse');
  expect(f.calls).toHaveLength(0);
});

test('waits for the library before searching', async () => {
  const f = mockFetch({ [search]: results([hit(1)]) });
  navigate('/search?q=knot');
  const screen = await render(Search);
  await expect.element(screen.getByRole('heading', { name: 'Results for “knot”' })).toBeVisible();
  expect(document.title).toBe('knot – Lorehouse');
  expect(f.calls).toHaveLength(0);
  await expect.element(screen.getByText('Searching…')).toBeVisible();
  await expect.element(screen.getByText(/No results/)).not.toBeInTheDocument();
  loadLibrary();
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).toBeVisible();
  expect(f.calls.map((c) => c.url)).toEqual(['/api/v1/search?q=knot&collection=sail_en_all_maxi&start=0&count=20']);
});

test('searches the largest collection and lists its results', async () => {
  const f = mockFetch({ [search]: results([hit(1), hit(2)]) });
  loadLibrary();
  navigate('/search?q=knot');
  const screen = await render(Search);
  const select = screen.getByRole('combobox', { name: 'Collection to search' });
  await expect.element(select).toHaveValue('sail_en_all_maxi');
  expect([...(select.element() as HTMLSelectElement).options].map((o) => [o.value, o.text])).toEqual([
    ['knots_en_all', 'Knots'],
    ['sail_en_all_maxi', 'Sail (maxi)'],
  ]);
  await expect.element(screen.getByText('2 results')).toBeVisible();
  await expect
    .element(screen.getByRole('link', { name: 'Knot 2' }))
    .toHaveAttribute('href', '/wiki/knots_en_all/Knot_2');
  await expect.element(screen.getByText('102 words')).toBeVisible();
  const snippet = screen.container.querySelector('.snippet b');
  expect(snippet?.textContent).toBe('knot');
  await expect.element(screen.getByRole('button', { name: 'More results' })).not.toBeInTheDocument();
  await expect.element(screen.getByText('Searching…')).not.toBeInTheDocument();
  expect(f.calls[0].url).toBe('/api/v1/search?q=knot&collection=sail_en_all_maxi&start=0&count=20');
});

test('searches the default collection from preferences', async () => {
  const f = mockFetch({ [search]: results([hit(1)]) });
  loadLibrary();
  prefs.default_collection = 'knots_en_all';
  navigate('/search?q=knot');
  await render(Search);
  await expect.poll(() => f.calls[0]?.url).toBe('/api/v1/search?q=knot&collection=knots_en_all&start=0&count=20');
});

test('the collection in the URL wins, and choosing another searches it', async () => {
  const f = mockFetch({ [search]: results([hit(1)]) });
  loadLibrary();
  navigate('/search?q=knot&collection=knots_en_all');
  const screen = await render(Search);
  const select = screen.getByRole('combobox', { name: 'Collection to search' });
  await expect.element(select).toHaveValue('knots_en_all');
  await userEvent.selectOptions(select, 'sail_en_all_maxi');
  expect(route.search).toBe('?q=knot&collection=sail_en_all_maxi');
  await expect
    .poll(() => f.calls.map((c) => c.url))
    .toEqual([
      '/api/v1/search?q=knot&collection=knots_en_all&start=0&count=20',
      '/api/v1/search?q=knot&collection=sail_en_all_maxi&start=0&count=20',
    ]);
});

test('More results loads the next page and appends it', async () => {
  const first = Array.from({ length: 20 }, (_, i) => hit(i));
  let next: (v: unknown) => void = () => {};
  const f = mockFetch({
    [search]: results(first, 21),
    'GET /api/v1/search?q=knot&collection=knots_en_all&start=20&count=20': () => new Promise((r) => (next = r)),
  });
  loadLibrary();
  navigate('/search?q=knot&collection=knots_en_all');
  const screen = await render(Search);
  const more = screen.getByRole('button', { name: 'More results' });
  await expect.element(screen.getByText('21 results')).toBeVisible();
  await more.click();
  await expect.element(more).toBeDisabled();
  await expect.element(screen.getByText('Searching…')).toBeVisible();
  next(results([hit(20)], 21));
  await expect.element(screen.getByRole('link', { name: 'Knot 20' })).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Knot 0' })).toBeVisible();
  expect(screen.container.querySelectorAll('.results li')).toHaveLength(21);
  await expect.element(more).not.toBeInTheDocument();
  expect(f.calls).toHaveLength(2);
});

test('a hit repeated on the next page is listed once, and paging goes on past it', async () => {
  const f = mockFetch({
    [search]: results([hit(1), hit(2), hit(2)], 45),
    'GET /api/v1/search?q=knot&collection=knots_en_all&start=3&count=20': results([hit(2), hit(3)], 45),
    'GET /api/v1/search?q=knot&collection=knots_en_all&start=5&count=20': results([], 45),
  });
  loadLibrary();
  navigate('/search?q=knot&collection=knots_en_all');
  const screen = await render(Search);
  const more = screen.getByRole('button', { name: 'More results' });
  await expect.element(screen.getByRole('link', { name: 'Knot 2' })).toBeVisible();
  expect(screen.container.querySelectorAll('.results li')).toHaveLength(2);
  await more.click();
  await expect.element(screen.getByRole('link', { name: 'Knot 3' })).toBeVisible();
  expect([...screen.container.querySelectorAll('.results li > a')].map((a) => a.textContent)).toEqual([
    'Knot 1',
    'Knot 2',
    'Knot 3',
  ]);
  // An empty page ends the paging, whatever the total said.
  await more.click();
  await expect.element(more).not.toBeInTheDocument();
  await expect.element(screen.getByText('45 results')).toBeVisible();
  expect(f.calls.map((c) => new URL(c.url, location.href).searchParams.get('start'))).toEqual(['0', '3', '5']);
});

test('shows Searching… until the first answer', async () => {
  mockFetch({ [search]: pending });
  loadLibrary();
  navigate('/search?q=knot');
  const screen = await render(Search);
  await expect.element(screen.getByText('Searching…')).toBeVisible();
  await expect.element(screen.getByText(/No results/)).not.toBeInTheDocument();
});

test('says when nothing matches, naming the collection', async () => {
  mockFetch({ [search]: results([]) });
  loadLibrary();
  navigate('/search?q=zzz&collection=knots_en_all');
  const screen = await render(Search);
  await expect.element(screen.getByText('No results in Knots.')).toBeVisible();
});

test('names an unknown collection as given', async () => {
  mockFetch({ [search]: results([]) });
  loadLibrary();
  navigate('/search?q=zzz&collection=mystery');
  const screen = await render(Search);
  await expect.element(screen.getByText('No results in mystery.')).toBeVisible();
});

test('a failed search says why', async () => {
  mockFetch({ [search]: json({ error: 'index missing' }, 500) });
  loadLibrary();
  navigate('/search?q=knot');
  const screen = await render(Search);
  await expect
    .element(screen.getByRole('alert'))
    .toHaveTextContent('Couldn’t load the results: index missing Try again');
  await expect.element(screen.getByText('Searching…')).not.toBeInTheDocument();
});

test('a failed next page keeps the results, and trying again gets that page', async () => {
  const nextPage = 'GET /api/v1/search?q=knot&collection=knots_en_all&start=1&count=20';
  const f = mockFetch({ [search]: results([hit(1)], 2), [nextPage]: json({ error: 'busy' }, 503) });
  loadLibrary();
  navigate('/search?q=knot&collection=knots_en_all');
  const screen = await render(Search);
  await screen.getByRole('button', { name: 'More results' }).click();
  await expect.element(screen.getByRole('alert')).toHaveTextContent('Couldn’t load the results: busy Try again');
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).toBeVisible();
  mockFetch({ [nextPage]: results([hit(2)], 2) });
  await screen.getByRole('button', { name: 'Try again' }).click();
  await expect.element(screen.getByRole('link', { name: 'Knot 2' })).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).toBeVisible();
  await expect.element(screen.getByRole('alert')).not.toBeInTheDocument();
  expect(f.calls).toHaveLength(2);
});

test('a network failure says why', async () => {
  mockFetch({ [search]: () => Promise.reject('offline') });
  loadLibrary();
  navigate('/search?q=knot');
  const screen = await render(Search);
  await expect.element(screen.getByRole('alert')).toHaveTextContent('Couldn’t load the results: offline Try again');
});

test('a new query cancels the last one, so its late answer is dropped', async () => {
  const late = slow();
  const f = mockFetch({
    'GET /api/v1/search?q=old&collection=knots_en_all&start=0&count=20': late.response,
    'GET /api/v1/search?q=new&collection=knots_en_all&start=0&count=20': pending,
    'GET /api/v1/search?q=newest&collection=knots_en_all&start=0&count=20': results([hit(9)]),
  });
  loadLibrary();
  navigate('/search?q=old&collection=knots_en_all');
  const screen = await render(Search);
  await expect.poll(() => f.calls).toHaveLength(1);
  navigate('/search?q=new&collection=knots_en_all');
  await expect.poll(() => f.calls).toHaveLength(2);
  late.finish(results([hit(1)]));
  navigate('/search?q=newest&collection=knots_en_all');
  await expect.element(screen.getByRole('link', { name: 'Knot 9' })).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).not.toBeInTheDocument();
  await expect.element(screen.getByRole('alert')).not.toBeInTheDocument();
  await expect.element(screen.getByText('Searching…')).not.toBeInTheDocument();
});

test('↑ and ↓ move between results', async () => {
  mockFetch({ [search]: results([hit(1), hit(2), hit(3)]) });
  loadLibrary();
  navigate('/search?q=knot');
  const screen = await render(Search);
  const [one, two, three] = [1, 2, 3].map((n) => screen.getByRole('link', { name: `Knot ${n}` }));
  await expect.element(one).toBeVisible();
  (one.element() as HTMLElement).focus();
  await userEvent.keyboard('{ArrowUp}');
  await expect.element(one).toHaveFocus();
  await userEvent.keyboard('{ArrowDown}');
  await expect.element(two).toHaveFocus();
  await userEvent.keyboard('{ArrowDown}');
  await userEvent.keyboard('{ArrowDown}');
  await expect.element(three).toHaveFocus();
  await userEvent.keyboard('{ArrowUp}');
  await expect.element(two).toHaveFocus();
  await userEvent.keyboard('{ArrowLeft}');
  await expect.element(two).toHaveFocus();
});

test('says why there is no collection to search', async () => {
  mockFetch();
  navigate('/search?q=knot');
  library.fail(new Error('down'));
  const screen = await render(Search);
  await expect.element(screen.getByRole('alert')).toHaveTextContent('Couldn’t load the collections: down Try again');
  library.set([]);
  await expect.element(screen.getByText('No collections are installed yet.')).toBeVisible();
  await expect.element(screen.getByText(/No results/)).not.toBeInTheDocument();
});

test('leaving the page, or clearing the query, cancels the search', async () => {
  const f = mockFetch({ [search]: pending });
  loadLibrary();
  navigate('/search?q=knot');
  const screen = await render(Search);
  await expect.element(screen.getByText('Searching…')).toBeVisible();
  const signal = () => (f.fn.mock.calls.at(-1)?.[1] as RequestInit).signal!;
  const first = signal();
  navigate('/search');
  await expect.element(screen.getByText('Type in the search box above.')).toBeVisible();
  expect(first.aborted).toBe(true);
  await expect.element(screen.getByText('Searching…')).not.toBeInTheDocument();
  navigate('/search?q=bend');
  await expect.poll(() => f.calls).toHaveLength(2);
  screen.unmount();
  expect(signal().aborted).toBe(true);
});
