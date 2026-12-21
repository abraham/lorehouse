import { expect, test } from 'vitest';
import { json, mockFetch } from '../test/fetch';
import { bookFixture } from '../test/fixtures';
import {
  bookName,
  booksByLanguage,
  currentBooks,
  defaultBook,
  findBook,
  languageName,
  library,
  loadBooks,
  packName,
  versionDate,
  versionsOf,
} from './books.svelte';
import { prefs } from './prefs.svelte';

const knotsOld = bookFixture({ book: 'knots_en_all_2026-08', alias: '', latest: false });
const knots = bookFixture();
const wiki = bookFixture({
  book: 'wiki_fr_all_2026-09',
  alias: 'wiki_fr_all',
  title: 'Wiki',
  language: 'fra',
  article_count: 900,
});

test('loadBooks fills the library, or records the error', async () => {
  mockFetch({ 'GET /api/v1/books': { books: [knots] } });
  await loadBooks();
  expect(library).toMatchObject({ books: [knots], loaded: true, error: '' });
  mockFetch({ 'GET /api/v1/books': json({ error: 'down' }, 503) });
  await loadBooks();
  expect(library).toMatchObject({ books: [knots], loaded: true, error: 'down' });
});

test('names and dates of versions', () => {
  expect(packName('knots_en_all_2026-10')).toBe('knots_en_all');
  expect(packName('knots_en_all')).toBe('knots_en_all');
  expect(versionDate('knots_en_all_2026-10')).toBe('2026-10');
  expect(versionDate('knots_en_all')).toBe('');
  expect(bookName(knots)).toBe('knots_en_all');
  expect(bookName(knotsOld)).toBe('knots_en_all_2026-08');
});

test('finding books and their versions', () => {
  library.books = [knotsOld, wiki, knots];
  expect(currentBooks()).toEqual([wiki, knots]);
  expect(findBook('knots_en_all')).toEqual(knots);
  expect(findBook('knots_en_all_2026-08')).toEqual(knotsOld);
  expect(findBook('nope')).toBeUndefined();
  expect(versionsOf('knots_en_all').map((b) => b.book)).toEqual(['knots_en_all_2026-10', 'knots_en_all_2026-08']);
  expect(versionsOf('gone_2020-01')).toEqual([]);
});

test('defaultBook is the preference if installed, else the largest', () => {
  expect(defaultBook()).toBe('');
  library.books = [knotsOld, knots, wiki];
  expect(defaultBook()).toBe('wiki_fr_all');
  prefs.default_book = 'knots_en_all';
  expect(defaultBook()).toBe('knots_en_all');
  prefs.default_book = 'knots_en_all_2026-08'; // not current
  expect(defaultBook()).toBe('wiki_fr_all');
});

test('languages are named from ISO 639-3 codes', () => {
  const name = (code: string) => new Intl.DisplayNames(undefined, { type: 'language' }).of(code);
  expect(languageName('eng')).toBe(name('en'));
  expect(languageName('eng,fra')).toBe('eng,fra');
  library.books = [wiki, knots, knotsOld];
  expect(booksByLanguage()).toEqual(
    [
      [name('en'), [knots]],
      [name('fr'), [wiki]],
    ].sort(([a], [b]) => String(a).localeCompare(String(b))),
  );
});
