import { beforeEach, expect, test, vi } from 'vitest';
import { tick } from 'svelte';
import { render, type RenderResult } from 'vitest-browser-svelte';
import { languageName } from '../../lib/collections.svelte';
import { session } from '../../lib/session.svelte';
import { json, mockFetch, pending, type Call } from '../../test/fetch';
import { resetAdmin } from '../../test/admin';
import { meFixture, settingsFixture } from '../../test/fixtures';
import Packs from './Packs.svelte';
import { admin, type Settings } from './state.svelte';

type Entry = {
  name: string;
  flavour: string;
  title: string;
  summary: string;
  language: string;
  category: string;
  date: string;
  size_bytes: number;
  article_count: number;
};

const entry = (over: Partial<Entry> = {}): Entry => ({
  name: 'wikipedia_en_all',
  flavour: 'maxi',
  title: 'Wikipedia',
  summary: 'The free encyclopedia',
  language: 'eng',
  category: 'wikipedia',
  date: '2026-11-01',
  size_bytes: 100e9,
  article_count: 6_800_000,
  ...over,
});

const facets = {
  languages: [
    { code: 'eng', name: 'English', count: 1200 },
    { code: 'fra', name: 'French', count: 300 },
  ],
  categories: ['wikipedia', 'stack_exchange'],
};

const facetsRoute = 'GET /api/admin/catalog/facets';
const catalog = 'GET /api/admin/catalog';
const search = (call: Call) => Object.fromEntries(new URL(call.url, location.href).searchParams);

beforeEach(() => {
  resetAdmin();
  session.set(meFixture({ is_admin: true }));
});

// The catalog waits for a pause in typing. Fake timers keep the timer of one
// test's page from firing during the next.
const typed = () => vi.advanceTimersByTimeAsync(250);

/** Types into the catalog search and lets the page react before the clock
 * moves: a real fill can resolve before the debounce timer is reset. */
async function typeSearch(s: RenderResult<typeof Packs>, text: string) {
  const box = s.getByRole('searchbox', { name: 'Search the catalog' }).element() as HTMLInputElement;
  box.value = text;
  box.dispatchEvent(new Event('input', { bubbles: true }));
  await tick();
}

/** Renders the page and, unless told not to, lets the first catalog request go. */
async function setup(
  routes: Record<string, unknown> = {},
  settings: Settings | null = settingsFixture(),
  { wait = true } = {},
) {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
  if (settings) admin.settings.set(settings);
  const f = mockFetch({ [facetsRoute]: facets, [catalog]: { total: 0, entries: [] }, ...routes });
  const s = await render(Packs);
  if (wait) await typed();
  return { f, s };
}

test('the packs kept up to date', async () => {
  const { s } = await setup(
    {},
    settingsFixture({
      packs: [
        { name: 'knots', flavour: '' },
        { name: 'ropes', flavour: 'maxi' },
      ],
    }),
  );
  const rows = s.getByRole('row');
  await expect.element(rows.nth(1)).toHaveTextContent('knots–Remove');
  await expect.element(rows.nth(2)).toHaveTextContent('ropesmaxiRemove');
  expect(s.container.querySelector('thead th:last-child')?.textContent).toBe('Actions');
});

test('no packs yet', async () => {
  const { s } = await setup({}, settingsFixture({ packs: [] }));
  await expect.element(s.getByText(/^No packs yet/)).toBeVisible();
  expect(s.getByRole('table').elements()).toHaveLength(0);
});

// Adding saves the whole list, so without the current one it would drop every other pack.
test('nothing can be added until the settings load', async () => {
  const { s } = await setup(
    { [catalog]: { total: 1, entries: [entry()] }, 'GET /api/admin/settings': settingsFixture() },
    null,
  );
  const add = s.getByRole('button', { name: 'Add' });
  await expect.element(add).toBeDisabled();
  await expect.element(s.getByText(/^No packs yet/)).not.toBeInTheDocument();
  admin.settings.fail(new Error('down'));
  await expect.element(s.getByRole('alert')).toHaveTextContent('Couldn’t load the settings: down Try again');
  await expect.element(add).toBeDisabled();
  await s.getByRole('button', { name: 'Try again' }).click();
  await expect.element(add).toBeEnabled();
});

test('removing a pack asks first', async () => {
  const confirm = vi.fn(() => false);
  vi.stubGlobal('confirm', confirm);
  const packs = [
    { name: 'knots', flavour: '' },
    { name: 'ropes', flavour: 'maxi' },
  ];
  const { f, s } = await setup(
    { 'PUT /api/admin/settings': (call: Call) => settingsFixture(call.body as Partial<Settings>) },
    settingsFixture({ packs }),
  );
  const remove = s.getByRole('row').nth(1).getByRole('button', { name: 'Remove' });
  await remove.click();
  expect(confirm).toHaveBeenCalledWith('Stop updating knots? Installed versions stay until you delete them.');
  expect(f.to('PUT', '/api/admin/settings')).toHaveLength(0);
  confirm.mockReturnValue(true);
  await remove.click();
  await expect.element(s.getByRole('status')).toHaveTextContent('knots removed.');
  const [call] = f.to('PUT', '/api/admin/settings');
  expect(call.body).toEqual({ packs: [{ name: 'ropes', flavour: 'maxi' }] });
  expect(call.headers['x-csrf-token']).toBe('csrf-1');
  expect(s.getByRole('row').elements()).toHaveLength(2);
});

test('browses the English catalog to start with', async () => {
  const { f, s } = await setup({
    [catalog]: { total: 2, entries: [entry(), entry({ name: 'ifixit', flavour: '' })] },
  });
  await expect.element(s.getByText('2 collections')).toBeVisible();
  const calls = f.to('GET', '/api/admin/catalog');
  expect(calls.map(search)).toEqual([{ q: '', lang: 'eng', category: '', count: '50', start: '0' }]);
  const language = s.getByRole('combobox', { name: 'Language' });
  await expect.element(language).toHaveValue('eng');
  expect(language.element().textContent).toBe('All languagesEnglish (1200)French (300)');
  const categories = s.getByRole('combobox', { name: 'Category' });
  expect(categories.element().textContent).toBe('All categorieswikipediastack_exchange');
  expect(s.getByRole('button', { name: 'More' }).elements()).toHaveLength(0);
});

test('an entry’s details', async () => {
  const { s } = await setup({
    [catalog]: {
      total: 2,
      entries: [entry(), entry({ name: 'ifixit', title: 'iFixit', flavour: '', category: '', language: 'fra' })],
    },
  });
  const items = s.getByRole('listitem');
  await expect
    .element(items.nth(0))
    .toHaveTextContent(
      `Wikipedia maxi ${languageName('eng')} wikipedia The free encyclopedia 100.0 GB · ${(6_800_000).toLocaleString()} articles · 2026-11-01 · wikipedia_en_all Add`,
    );
  await expect.element(items.nth(1).getByText('iFixit')).toBeVisible();
  expect(items.nth(1).element().querySelectorAll('.badge')).toHaveLength(1);
  await expect.element(items.nth(1).getByText(languageName('fra'))).toBeVisible();
});

test('one collection', async () => {
  const { s } = await setup({ [catalog]: { total: 1, entries: [entry()] } });
  await expect.element(s.getByText('1 collection', { exact: true })).toBeVisible();
});

test('loading', async () => {
  const { s } = await setup({ [catalog]: pending });
  await expect.element(s.getByText('Loading…')).toBeVisible();
});

test('without facets there’s English and all languages', async () => {
  const { s } = await setup({ [facetsRoute]: pending });
  const language = s.getByRole('combobox', { name: 'Language' });
  expect(language.element().textContent).toBe(`All languages${languageName('eng')}`);
  expect(s.getByRole('combobox', { name: 'Category' }).element().textContent).toBe('All categories');
});

test('a facets failure stays after the catalog loads', async () => {
  const { s } = await setup({ [facetsRoute]: json({ error: 'catalog unreachable' }, 502) }, undefined, {
    wait: false,
  });
  const alert = s.getByRole('alert');
  await expect
    .element(alert)
    .toHaveTextContent('Couldn’t load the languages and categories: catalog unreachable Try again');
  await typed();
  await expect.element(s.getByText('0 collections')).toBeVisible();
  await expect
    .element(alert)
    .toHaveTextContent('Couldn’t load the languages and categories: catalog unreachable Try again');
});

test('a catalog failure', async () => {
  const { s } = await setup({ [catalog]: json({ error: 'upstream timeout' }, 504) });
  await expect.element(s.getByRole('alert')).toHaveTextContent('Couldn’t load the catalog: upstream timeout Try again');
  await expect.element(s.getByText('0 collections')).not.toBeInTheDocument();
  mockFetch({ [catalog]: { total: 1, entries: [entry()] } });
  await s.getByRole('button', { name: 'Try again' }).click();
  await expect.element(s.getByText('1 collection', { exact: true })).toBeVisible();
});

test('a catalog failure that isn’t an Error', async () => {
  const { s } = await setup({
    [catalog]: () => {
      throw 'offline';
    },
  });
  await expect.element(s.getByRole('alert')).toHaveTextContent('Couldn’t load the catalog: offline Try again');
});

test('searching waits for a pause in typing', async () => {
  const { f, s } = await setup({}, undefined, { wait: false });
  await typeSearch(s, 'wiki');
  await vi.advanceTimersByTimeAsync(200);
  await typeSearch(s, '  wikipedia ');
  await vi.advanceTimersByTimeAsync(249);
  expect(f.to('GET', '/api/admin/catalog')).toHaveLength(0);
  await vi.advanceTimersByTimeAsync(1);
  expect(f.to('GET', '/api/admin/catalog').map((c) => search(c).q)).toEqual(['wikipedia']);
});

test('filtering by language and category', async () => {
  const { f, s } = await setup({}, undefined, { wait: false });
  await s.getByRole('combobox', { name: 'Language' }).selectOptions('fra');
  await s.getByRole('combobox', { name: 'Category' }).selectOptions('wikipedia');
  await typed();
  const calls = f.to('GET', '/api/admin/catalog');
  expect(calls).toHaveLength(1);
  expect(search(calls[0])).toMatchObject({ lang: 'fra', category: 'wikipedia' });
  await s.getByRole('combobox', { name: 'Language' }).selectOptions('');
  await typed();
  expect(search(f.to('GET', '/api/admin/catalog')[1])).toMatchObject({ lang: '' });
});

test('a new search drops the answer to the last one', async () => {
  let n = 0;
  const { f, s } = await setup({
    [catalog]: () => (n++ === 0 ? pending() : { total: 1, entries: [entry({ title: 'Second' })] }),
  });
  await expect.element(s.getByText('Loading…')).toBeVisible();
  await typeSearch(s, 'second');
  await typed();
  await expect.element(s.getByText('Second')).toBeVisible();
  await expect.element(s.getByText('1 collection', { exact: true })).toBeVisible();
  expect(s.getByRole('alert').elements()).toHaveLength(0);
  expect(f.to('GET', '/api/admin/catalog')).toHaveLength(2);
});

test('an answer arriving after a newer search started is dropped', async () => {
  let finish!: () => void;
  const slow = new ReadableStream<Uint8Array>({
    start(controller) {
      finish = () => {
        controller.enqueue(
          new TextEncoder().encode(JSON.stringify({ total: 9, entries: [entry({ title: 'Stale' })] })),
        );
        controller.close();
      };
    },
  });
  let answer!: (value: unknown) => void;
  const second = new Promise((resolve) => (answer = resolve));
  let n = 0;
  const { s } = await setup({
    [catalog]: () => (n++ === 0 ? new Response(slow, { headers: { 'Content-Type': 'application/json' } }) : second),
  });
  await typeSearch(s, 'fresh');
  await typed();
  // The first answer's body only arrives now, after the second search started.
  finish();
  await expect.element(s.getByText('Loading…')).toBeVisible();
  expect(s.getByText('Stale').elements()).toHaveLength(0);
  answer({ total: 1, entries: [entry({ title: 'Fresh' })] });
  await expect.element(s.getByText('Fresh')).toBeVisible();
  expect(s.getByText('Stale').elements()).toHaveLength(0);
});

test('more results are appended', async () => {
  const { f, s } = await setup({
    [catalog]: (call: Call) =>
      search(call).start === '0'
        ? { total: 2, entries: [entry({ title: 'First' })] }
        : { total: 2, entries: [entry({ name: 'second', title: 'Second' })] },
  });
  await s.getByRole('button', { name: 'More' }).click();
  await expect.element(s.getByText('Second')).toBeVisible();
  await expect.element(s.getByText('First')).toBeVisible();
  const calls = f.to('GET', '/api/admin/catalog');
  expect(search(calls[1])).toEqual({ q: '', lang: 'eng', category: '', count: '50', start: '1' });
  await expect.element(s.getByRole('button', { name: 'More' })).not.toBeInTheDocument();
});

test('adding a pack from the catalog', async () => {
  const { f, s } = await setup({
    [catalog]: { total: 1, entries: [entry()] },
    'PUT /api/admin/settings': (call: Call) => settingsFixture(call.body as Partial<Settings>),
  });
  await s.getByRole('button', { name: 'Add' }).click();
  await expect.element(s.getByRole('status')).toHaveTextContent('Wikipedia added and queued for download.');
  expect(f.to('PUT', '/api/admin/settings')[0].body).toEqual({
    packs: [
      { name: 'knots_en_all', flavour: '' },
      { name: 'wikipedia_en_all', flavour: 'maxi' },
    ],
  });
  await expect.element(s.getByRole('listitem').getByText('added')).toHaveClass('badge good');
  expect(s.getByRole('button', { name: 'Add' }).elements()).toHaveLength(0);
});

test('one save at a time, so a second add can’t drop the first', async () => {
  let finish!: (body: unknown) => void;
  const { f, s } = await setup({
    [catalog]: { total: 2, entries: [entry(), entry({ name: 'wiktionary_en_all', title: 'Wiktionary' })] },
    'PUT /api/admin/settings': (call: Call) =>
      new Promise((resolve) => (finish = () => resolve(settingsFixture(call.body as Partial<Settings>)))),
  });
  await expect.element(s.getByRole('button', { name: 'Add' }).last()).toBeVisible();
  const [wikipedia, wiktionary] = s.getByRole('button', { name: 'Add' }).elements() as HTMLButtonElement[];
  wikipedia.click();
  wiktionary.click();
  await expect.element(s.getByRole('button', { name: 'Add' }).last()).toBeDisabled();
  await expect.element(s.getByRole('button', { name: 'Remove' })).toBeDisabled();
  expect(f.to('PUT', '/api/admin/settings')).toHaveLength(1);
  finish(null);
  await expect.element(s.getByRole('status')).toHaveTextContent('Wikipedia added and queued for download.');
  await s.getByRole('button', { name: 'Add' }).click();
  await expect.poll(() => f.to('PUT', '/api/admin/settings')).toHaveLength(2);
  expect(f.to('PUT', '/api/admin/settings')[1].body).toEqual({
    packs: [
      { name: 'knots_en_all', flavour: '' },
      { name: 'wikipedia_en_all', flavour: 'maxi' },
      { name: 'wiktionary_en_all', flavour: 'maxi' },
    ],
  });
});

test('a pack with the same name in another flavour isn’t added yet', async () => {
  const { s } = await setup(
    { [catalog]: { total: 1, entries: [entry({ flavour: 'nopic' })] } },
    settingsFixture({ packs: [{ name: 'wikipedia_en_all', flavour: 'maxi' }] }),
  );
  await expect.element(s.getByRole('button', { name: 'Add' })).toBeVisible();
});

test('a failed add shows why, cleared by the next one', async () => {
  const { s } = await setup({
    [catalog]: { total: 1, entries: [entry()] },
    'PUT /api/admin/settings': json({ error: 'not in the catalog' }, 400),
  });
  const add = s.getByRole('button', { name: 'Add' });
  await add.click();
  await expect.element(s.getByRole('alert')).toHaveTextContent('not in the catalog');
  mockFetch({
    'PUT /api/admin/settings': () => {
      throw 'offline';
    },
  });
  await add.click();
  await expect.element(s.getByRole('alert')).toHaveTextContent('offline');
  mockFetch({ 'PUT /api/admin/settings': pending });
  await add.click();
  await expect.element(s.getByRole('alert')).not.toBeInTheDocument();
  await expect.element(s.getByRole('status')).toHaveTextContent('Saving…');
});

test('leaving before the search starts sends nothing', async () => {
  const { f, s } = await setup({}, undefined, { wait: false });
  await s.unmount();
  await typed();
  expect(f.to('GET', '/api/admin/catalog')).toHaveLength(0);
});

test('leaving cancels the catalog request in flight', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
  admin.settings.set(settingsFixture());
  const signals: AbortSignal[] = [];
  vi.stubGlobal(
    'fetch',
    vi.fn((url: string, init: RequestInit = {}) => {
      if (url.startsWith('/api/admin/catalog?') && init.signal) signals.push(init.signal);
      return new Promise(() => {});
    }),
  );
  const s = await render(Packs);
  await typed();
  expect(signals).toHaveLength(1);
  expect(signals[0].aborted).toBe(false);
  await s.unmount();
  expect(signals[0].aborted).toBe(true);
});
