import { expect, test } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { session } from '../lib/session.svelte';
import { json, mockFetch, pending } from '../test/fetch';
import { articleFixture, bookmarkFixture, meFixture } from '../test/fixtures';
import BookmarkButtons from './BookmarkButtons.svelte';

const check = 'GET /api/me/bookmarks/check';
const none = { bookmarks: null, reading: null };

async function setup(routes: Record<string, unknown>, article = articleFixture()) {
  session.set(meFixture());
  const f = mockFetch(routes);
  let error = '';
  const screen = await render(BookmarkButtons, {
    article,
    get error() {
      return error;
    },
    set error(v: string) {
      error = v;
    },
  });
  return {
    f,
    screen,
    bookmark: screen.getByRole('button', { name: /[☆★] Bookmark/ }),
    reading: screen.getByRole('button', { name: /Read later|reading list/ }),
    error: () => error,
  };
}

test('shows the article’s bookmarks from the check', async () => {
  const { f, bookmark, reading } = await setup({ [check]: { bookmarks: bookmarkFixture(), reading: null } });
  await expect.element(bookmark).toHaveTextContent('★ Bookmarked');
  await expect.element(bookmark).toHaveAttribute('aria-pressed', 'true');
  await expect.element(reading).toHaveTextContent('+ Read later');
  expect(f.calls[0].url).toBe('/api/me/bookmarks/check?collection=knots_en_all&path=Bowline');
});

test('adding and removing a bookmark', async () => {
  const added = bookmarkFixture({ id: 7, list: 'reading' });
  const { f, reading } = await setup({
    [check]: none,
    'POST /api/me/bookmarks': added,
    'DELETE /api/me/bookmarks/7': json(null, 204),
  });
  await reading.click();
  await expect.element(reading).toHaveTextContent('✓ On reading list');
  expect(f.to('POST', '/api/me/bookmarks')[0].body).toEqual({
    collection: 'knots_en_all_2026-10',
    path: 'Bowline',
    title: 'Bowline',
    list: 'reading',
  });
  await reading.click();
  await expect.element(reading).toHaveTextContent('+ Read later');
  expect(f.to('DELETE', '/api/me/bookmarks/7')).toHaveLength(1);
});

test('never deletes another article’s bookmark', async () => {
  const other = bookmarkFixture({ path: 'Sheet_bend' });
  const { f, bookmark, error } = await setup({ [check]: { bookmarks: other, reading: null } });
  await expect.element(bookmark).toHaveTextContent('★ Bookmarked');
  await bookmark.click();
  await expect.poll(error).toBe('Reload and try again.');
  expect(f.to('DELETE', `/api/me/bookmarks/${other.id}`)).toHaveLength(0);
});

test('a failed save reports the server’s message', async () => {
  const { bookmark, error } = await setup({ [check]: none, 'POST /api/me/bookmarks': json({ error: 'full' }, 507) });
  await bookmark.click();
  await expect.poll(error).toBe('full');
  await expect.element(bookmark).toHaveTextContent('☆ Bookmark');
});

test('a failed check says so, and can be tried again', async () => {
  const { error, bookmark, screen } = await setup({ [check]: json({ error: 'down' }, 503) });
  await expect.poll(error).toBe('Couldn’t check this article’s bookmarks: down');
  // Not knowing what's bookmarked, it can't add or remove.
  await expect.element(bookmark).toBeDisabled();
  mockFetch({ [check]: { bookmarks: bookmarkFixture(), reading: null } });
  await screen.getByRole('button', { name: 'Check again' }).click();
  await expect.element(bookmark).toHaveTextContent('★ Bookmarked');
  await expect.element(bookmark).toBeEnabled();
  expect(error()).toBe('');
});

test('disabled while the next article loads, and while saving', async () => {
  const { bookmark, screen } = await setup({ [check]: none }, null as never);
  await expect.element(bookmark).toBeDisabled();
  await screen.rerender({ article: articleFixture() });
  await expect.element(bookmark).toBeEnabled();
  mockFetch({ [check]: none, 'POST /api/me/bookmarks': pending });
  await bookmark.click();
  await expect.element(bookmark).toBeDisabled();
});

test('a new article starts empty, without the last one’s error', async () => {
  const { bookmark, screen, error } = await setup({ [check]: json({ error: 'down' }, 503) });
  await expect.poll(error).not.toBe('');
  mockFetch({ [check]: pending });
  await screen.rerender({ article: articleFixture({ path: 'Sheet_bend' }) });
  await expect.poll(error).toBe('');
  await expect.element(bookmark).toHaveTextContent('☆ Bookmark');
});
