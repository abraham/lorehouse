import { expect, test, vi } from 'vitest';
import { userEvent } from 'vitest/browser';
import { render } from 'vitest-browser-svelte';
import { formatDate } from '../../lib/api';
import { session } from '../../lib/session.svelte';
import type { Bookmark } from '../../lib/types';
import { json, mockFetch, pending } from '../../test/fetch';
import { bookmarkFixture, meFixture } from '../../test/fixtures';
import Bookmarks from './Bookmarks.svelte';

const list = 'GET /api/me/bookmarks';
const page = (bookmarks: Bookmark[], total = bookmarks.length) => ({ bookmarks, total });
const bm = (id: number, over: Partial<Bookmark> = {}) =>
  bookmarkFixture({ id, title: `Knot ${id}`, path: `Knot_${id}`, url: `/wiki/knots_en_all/Knot_${id}`, ...over });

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

async function setup(routes: Record<string, unknown>, which: 'bookmarks' | 'reading' = 'bookmarks') {
  session.set(meFixture());
  const f = mockFetch(routes);
  const screen = await render(Bookmarks, { list: which });
  return { f, screen, urls: () => f.calls.filter((c) => c.method === 'GET').map((c) => c.url) };
}

function type(input: HTMLInputElement, value: string) {
  input.value = value;
  input.dispatchEvent(new Event('input', { bubbles: true }));
}

test('lists bookmarks with their notes', async () => {
  const { screen, urls } = await setup({ [list]: page([bm(1, { note: 'Sailing' }), bm(2)]) });
  await expect
    .element(screen.getByRole('link', { name: 'Knot 1' }))
    .toHaveAttribute('href', '/wiki/knots_en_all/Knot_1');
  await expect.element(screen.getByRole('textbox', { name: 'Note for Knot 1' })).toHaveValue('Sailing');
  await expect.element(screen.getByRole('textbox', { name: 'Note for Knot 2' })).toHaveValue('');
  await expect.element(screen.getByText(formatDate(1_790_000_000)).first()).toBeVisible();
  await expect.element(screen.getByRole('button', { name: 'Mark read' })).not.toBeInTheDocument();
  await expect.element(screen.getByRole('button', { name: /More/ })).not.toBeInTheDocument();
  await expect.element(screen.getByRole('group', { name: 'Show' })).not.toBeInTheDocument();
  expect(urls()).toEqual(['/api/me/bookmarks?list=bookmarks&sort=newest&limit=50&offset=0']);
});

test('a second click on More while a page loads asks for it once', async () => {
  const next = slow();
  const { screen, urls } = await setup({
    [list]: page(
      Array.from({ length: 50 }, (_, i) => bm(i + 1)),
      52,
    ),
    'GET /api/me/bookmarks?list=bookmarks&sort=newest&limit=50&offset=50': next.response,
  });
  const more = screen.getByRole('button', { name: 'More (2)' });
  await expect.element(more).toBeVisible();
  const button = more.element() as HTMLButtonElement;
  button.click();
  button.click();
  await expect.element(more).toBeDisabled();
  next.finish(page([bm(51), bm(52)], 52));
  await expect.element(screen.getByRole('link', { name: 'Knot 52' })).toBeVisible();
  expect(screen.getByRole('link', { name: 'Knot 52' }).elements()).toHaveLength(1);
  expect(urls()).toHaveLength(2);
});

test('says which bookmarks are only in an old version, or gone', async () => {
  const { screen } = await setup({
    [list]: page([
      bm(1, { availability: 'version', version: 'knots_en_all_2026-08' }),
      bm(2, { availability: 'missing' }),
    ]),
  });
  await expect.element(screen.getByText(/from the knots_en_all_2026-08 version; not in the newest/)).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).toBeVisible();
  await expect.element(screen.getByText('Knot 2', { exact: true })).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Knot 2' })).not.toBeInTheDocument();
  await expect.element(screen.getByText(/no longer available/)).toBeVisible();
});

test('says when there are no bookmarks, only once loaded', async () => {
  let answer: (v: unknown) => void = () => {};
  const { screen } = await setup({ [list]: () => new Promise((r) => (answer = r)) });
  await expect.element(screen.getByRole('combobox', { name: 'Sort' })).toBeVisible();
  await expect.element(screen.getByText(/No bookmarks yet/)).not.toBeInTheDocument();
  answer(page([]));
  await expect.element(screen.getByText('No bookmarks yet. Use ☆ Bookmark on any article.')).toBeVisible();
});

test('the reading list shows unread or read items', async () => {
  const { screen, urls } = await setup(
    {
      'GET /api/me/bookmarks?list=reading&sort=newest&limit=50&offset=0&read=false': page([]),
      'GET /api/me/bookmarks?list=reading&sort=newest&limit=50&offset=0&read=true': page([]),
    },
    'reading',
  );
  const unread = screen.getByRole('button', { name: 'Unread' });
  const read = screen.getByRole('button', { name: 'Read', exact: true });
  await expect.element(unread).toHaveAttribute('aria-pressed', 'true');
  await expect.element(screen.getByText('Nothing to read. Use + Read later on any article.')).toBeVisible();
  await read.click();
  await expect.element(read).toHaveAttribute('aria-pressed', 'true');
  await expect.element(unread).toHaveAttribute('aria-pressed', 'false');
  await expect.element(screen.getByText('Nothing marked as read yet.')).toBeVisible();
  await unread.click();
  await expect.poll(urls).toHaveLength(3);
  expect(urls()[1]).toBe('/api/me/bookmarks?list=reading&sort=newest&limit=50&offset=0&read=true');
});

test('marking reading-list items read or unread moves them away', async () => {
  const { f, screen } = await setup(
    {
      'GET /api/me/bookmarks?list=reading&sort=newest&limit=50&offset=0&read=false': page([bm(1), bm(2)], 3),
      'GET /api/me/bookmarks?list=reading&sort=newest&limit=50&offset=0&read=true': page([bm(3, { read_at: 1 })]),
      'PATCH /api/me/bookmarks/1': bm(1, { read_at: 1 }),
      'PATCH /api/me/bookmarks/3': bm(3),
    },
    'reading',
  );
  await expect.element(screen.getByRole('button', { name: 'More (1)' })).toBeVisible();
  await screen.getByRole('button', { name: 'Mark read' }).first().click();
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).not.toBeInTheDocument();
  await expect.element(screen.getByRole('button', { name: 'More (1)' })).toBeVisible();
  expect(f.to('PATCH', '/api/me/bookmarks/1')[0].body).toEqual({ read: true });
  await expect.element(screen.getByRole('textbox', { name: /Note for/ })).not.toBeInTheDocument();

  await screen.getByRole('button', { name: 'Read', exact: true }).click();
  await screen.getByRole('button', { name: 'Mark unread' }).click();
  await expect.element(screen.getByText('Nothing marked as read yet.')).toBeVisible();
  expect(f.to('PATCH', '/api/me/bookmarks/3')[0].body).toEqual({ read: false });
});

test('More loads the next page', async () => {
  const first = Array.from({ length: 50 }, (_, i) => bm(i + 1));
  const { screen, urls } = await setup({
    [list]: page(first, 52),
    'GET /api/me/bookmarks?list=bookmarks&sort=newest&limit=50&offset=50': page([bm(51), bm(52)], 52),
  });
  await screen.getByRole('button', { name: 'More (2)' }).click();
  await expect.element(screen.getByRole('link', { name: 'Knot 52' })).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Knot 1', exact: true })).toBeVisible();
  await expect.element(screen.getByRole('button', { name: /More/ })).not.toBeInTheDocument();
  expect(urls()[1]).toBe('/api/me/bookmarks?list=bookmarks&sort=newest&limit=50&offset=50');
});

test('sorting asks the server again', async () => {
  const { screen, urls } = await setup({ [list]: page([bm(1)]) });
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).toBeVisible();
  await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Sort' }), 'title');
  await expect.poll(urls).toHaveLength(2);
  expect(urls()[1]).toBe('/api/me/bookmarks?list=bookmarks&sort=title&limit=50&offset=0');
});

test('the filter searches once typing pauses', async () => {
  const { screen, urls } = await setup({
    [list]: page([bm(1)]),
    'GET /api/me/bookmarks?list=bookmarks&sort=newest&limit=50&offset=0&q=bow': page([]),
  });
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).toBeVisible();
  const input = screen.getByRole('searchbox', { name: 'Filter' }).element() as HTMLInputElement;
  vi.useFakeTimers();
  type(input, 'b');
  vi.advanceTimersByTime(150);
  type(input, ' bow ');
  vi.advanceTimersByTime(199);
  expect(urls()).toHaveLength(1);
  vi.advanceTimersByTime(1);
  vi.useRealTimers();
  await expect.element(screen.getByText('Nothing matches “bow”.')).toBeVisible();
  expect(urls()).toEqual([
    '/api/me/bookmarks?list=bookmarks&sort=newest&limit=50&offset=0',
    '/api/me/bookmarks?list=bookmarks&sort=newest&limit=50&offset=0&q=bow',
  ]);
});

test('editing a note saves it, unless it is unchanged', async () => {
  const { f, screen } = await setup({
    [list]: page([bm(1, { note: 'old' })]),
    'PATCH /api/me/bookmarks/1': bm(1, { note: 'Climbing' }),
  });
  const note = screen.getByRole('textbox', { name: 'Note for Knot 1' });
  await expect.element(note).toHaveValue('old');
  const input = note.element() as HTMLInputElement;
  input.dispatchEvent(new Event('change', { bubbles: true }));
  await expect.element(note).toHaveValue('old');
  expect(f.to('PATCH', '/api/me/bookmarks/1')).toHaveLength(0);
  input.value = 'climbing';
  input.dispatchEvent(new Event('change', { bubbles: true }));
  await expect.element(note).toHaveValue('Climbing');
  expect(f.to('PATCH', '/api/me/bookmarks/1')[0].body).toEqual({ note: 'climbing' });
  expect(f.to('PATCH', '/api/me/bookmarks/1')[0].headers['x-csrf-token']).toBe('csrf-1');
});

test('Remove deletes the bookmark', async () => {
  const { f, screen } = await setup({
    [list]: page([bm(1), bm(2)], 3),
    'DELETE /api/me/bookmarks/1': json(null, 204),
  });
  await expect.element(screen.getByRole('button', { name: 'More (1)' })).toBeVisible();
  await screen.getByRole('button', { name: 'Remove' }).first().click();
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).not.toBeInTheDocument();
  await expect.element(screen.getByRole('link', { name: 'Knot 2' })).toBeVisible();
  await expect.element(screen.getByRole('button', { name: 'More (1)' })).toBeVisible();
  expect(f.to('DELETE', '/api/me/bookmarks/1')).toHaveLength(1);
});

test('a failed action says why in its own row, and clears on the next one', async () => {
  const { screen } = await setup({
    [list]: page([bm(1), bm(2)]),
    'DELETE /api/me/bookmarks/1': json({ error: 'locked' }, 409),
    'DELETE /api/me/bookmarks/2': () => Promise.reject('offline'),
  });
  const rows = screen.getByRole('listitem');
  await rows.nth(0).getByRole('button', { name: 'Remove' }).click();
  await expect.element(rows.nth(0).getByRole('alert')).toHaveTextContent('locked');
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).toBeVisible();
  await rows.nth(1).getByRole('button', { name: 'Remove' }).click();
  await expect.element(rows.nth(1).getByRole('alert')).toHaveTextContent('offline');
  await expect.element(rows.nth(0).getByRole('alert')).toHaveTextContent('locked');
  mockFetch({ 'DELETE /api/me/bookmarks/1': pending });
  await rows.nth(0).getByRole('button', { name: 'Remove' }).click();
  await expect.element(rows.nth(0).getByRole('alert')).not.toBeInTheDocument();
  await expect.element(rows.nth(0).getByRole('button', { name: 'Remove' })).toBeDisabled();
  await expect.element(rows.nth(1).getByRole('button', { name: 'Remove' })).toBeEnabled();
});

test('a note that couldn’t be saved stays, and trying again saves it', async () => {
  const patch = 'PATCH /api/me/bookmarks/1';
  const { screen } = await setup({ [list]: page([bm(1)]), [patch]: json({ error: 'busy' }, 503) });
  const note = screen.getByRole('textbox', { name: 'Note for Knot 1' });
  await expect.element(note).toHaveValue('');
  const input = note.element() as HTMLInputElement;
  input.value = 'climbing';
  input.dispatchEvent(new Event('change', { bubbles: true }));
  await expect.element(screen.getByRole('alert')).toHaveTextContent('Couldn’t save the note: busy Try again');
  await expect.element(note).toHaveValue('climbing');
  let answer!: (v: unknown) => void;
  const f = mockFetch({ [patch]: () => new Promise((r) => (answer = r)) });
  await screen.getByRole('button', { name: 'Try again' }).click();
  await expect.element(screen.getByRole('status')).toHaveTextContent('Saving…');
  answer(bm(1, { note: 'climbing' }));
  await expect.element(screen.getByRole('status')).toHaveTextContent('Note saved.');
  expect(f.calls[0].body).toEqual({ note: 'climbing' });
});

test('a bookmark removed while the next page loads stays removed', async () => {
  const next = slow();
  const { screen } = await setup({
    [list]: page([bm(1), bm(2)], 3),
    'GET /api/me/bookmarks?list=bookmarks&sort=newest&limit=50&offset=2': next.response,
    'DELETE /api/me/bookmarks/1': json(null, 204),
  });
  await screen.getByRole('button', { name: 'More (1)' }).click();
  await screen.getByRole('button', { name: 'Remove' }).first().click();
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).not.toBeInTheDocument();
  next.finish(page([bm(3)], 2));
  await expect.element(screen.getByRole('link', { name: 'Knot 3' })).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).not.toBeInTheDocument();
});

test('a failed load says why', async () => {
  const { screen } = await setup({ [list]: json({ error: 'database busy' }, 503) });
  await expect
    .element(screen.getByRole('alert'))
    .toHaveTextContent('Couldn’t load your bookmarks: database busy Try again');
  await expect.element(screen.getByText(/No bookmarks yet/)).not.toBeInTheDocument();
});

test('a failed next page keeps the bookmarks, and trying again gets that page', async () => {
  const nextPage = 'GET /api/me/bookmarks?list=bookmarks&sort=newest&limit=50&offset=1';
  const { screen } = await setup({ [list]: page([bm(1)], 2), [nextPage]: json({ error: 'busy' }, 503) });
  await screen.getByRole('button', { name: 'More (1)' }).click();
  await expect.element(screen.getByRole('alert')).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).toBeVisible();
  mockFetch({ [nextPage]: page([bm(2)], 2) });
  await screen.getByRole('button', { name: 'Try again' }).click();
  await expect.element(screen.getByRole('link', { name: 'Knot 2' })).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).toBeVisible();
});

test('a network failure on load says why', async () => {
  const { screen } = await setup({ [list]: () => Promise.reject('offline') });
  await expect.element(screen.getByRole('alert')).toHaveTextContent('Couldn’t load your bookmarks: offline Try again');
});

test('switching lists drops the last list’s late answer', async () => {
  const late = slow();
  const { screen, urls } = await setup({
    'GET /api/me/bookmarks?list=bookmarks&sort=newest&limit=50&offset=0': late.response,
    'GET /api/me/bookmarks?list=bookmarks&sort=oldest&limit=50&offset=0': pending,
    'GET /api/me/bookmarks?list=reading&sort=oldest&limit=50&offset=0&read=false': page([bm(9)]),
  });
  await expect.poll(urls).toHaveLength(1);
  await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Sort' }), 'oldest');
  await expect.poll(urls).toHaveLength(2);
  late.finish(page([bm(1)]));
  await screen.rerender({ list: 'reading' });
  await expect.element(screen.getByRole('link', { name: 'Knot 9' })).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).not.toBeInTheDocument();
  await expect.element(screen.getByRole('alert')).not.toBeInTheDocument();
});

test('a later load clears an earlier failure', async () => {
  let fail = true;
  const { screen } = await setup({ [list]: () => (fail ? json({ error: 'down' }, 503) : page([bm(1)])) });
  await expect.element(screen.getByRole('alert')).toHaveTextContent('Couldn’t load your bookmarks: down Try again');
  fail = false;
  await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Sort' }), 'title');
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).toBeVisible();
  await expect.element(screen.getByRole('alert')).not.toBeInTheDocument();
});

test('a reload shows no More count until its answer', async () => {
  const { screen } = await setup({ [list]: page([bm(1)], 3) });
  await expect.element(screen.getByRole('button', { name: 'More (2)' })).toBeVisible();
  mockFetch({ [list]: pending });
  await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Sort' }), 'title');
  await expect.element(screen.getByRole('button', { name: /More/ })).not.toBeInTheDocument();
});
