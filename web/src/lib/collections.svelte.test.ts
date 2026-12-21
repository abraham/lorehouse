import { expect, test } from 'vitest';
import { json, mockFetch } from '../test/fetch';
import { collectionFixture } from '../test/fixtures';
import {
  collectionName,
  collectionsByLanguage,
  currentCollections,
  defaultCollection,
  findCollection,
  languageName,
  library,
  loadCollections,
  packName,
  versionDate,
  versionsOf,
} from './collections.svelte';
import { prefs } from './prefs.svelte';

const knotsOld = collectionFixture({ collection: 'knots_en_all_2026-08', alias: '', latest: false });
const knots = collectionFixture();
const wiki = collectionFixture({
  collection: 'wiki_fr_all_2026-09',
  alias: 'wiki_fr_all',
  title: 'Wiki',
  language: 'fra',
  article_count: 900,
});

test('loadCollections fills the library, or records the error', async () => {
  mockFetch({ 'GET /api/v1/collections': { collections: [knots] } });
  await loadCollections();
  expect(library).toMatchObject({ collections: [knots], loaded: true, error: '' });
  mockFetch({ 'GET /api/v1/collections': json({ error: 'down' }, 503) });
  await loadCollections();
  expect(library).toMatchObject({ collections: [knots], loaded: true, error: 'down' });
});

test('names and dates of versions', () => {
  expect(packName('knots_en_all_2026-10')).toBe('knots_en_all');
  expect(packName('knots_en_all')).toBe('knots_en_all');
  expect(versionDate('knots_en_all_2026-10')).toBe('2026-10');
  expect(versionDate('knots_en_all')).toBe('');
  expect(collectionName(knots)).toBe('knots_en_all');
  expect(collectionName(knotsOld)).toBe('knots_en_all_2026-08');
});

test('finding collections and their versions', () => {
  library.collections = [knotsOld, wiki, knots];
  expect(currentCollections()).toEqual([wiki, knots]);
  expect(findCollection('knots_en_all')).toEqual(knots);
  expect(findCollection('knots_en_all_2026-08')).toEqual(knotsOld);
  expect(findCollection('nope')).toBeUndefined();
  expect(versionsOf('knots_en_all').map((b) => b.collection)).toEqual(['knots_en_all_2026-10', 'knots_en_all_2026-08']);
  expect(versionsOf('gone_2020-01')).toEqual([]);
});

test('defaultCollection is the preference if installed, else the largest', () => {
  expect(defaultCollection()).toBe('');
  library.collections = [knotsOld, knots, wiki];
  expect(defaultCollection()).toBe('wiki_fr_all');
  prefs.default_collection = 'knots_en_all';
  expect(defaultCollection()).toBe('knots_en_all');
  prefs.default_collection = 'knots_en_all_2026-08'; // not current
  expect(defaultCollection()).toBe('wiki_fr_all');
});

test('languages are named from ISO 639-3 codes', () => {
  const name = (code: string) => new Intl.DisplayNames(undefined, { type: 'language' }).of(code);
  expect(languageName('eng')).toBe(name('en'));
  expect(languageName('eng,fra')).toBe('eng,fra');
  library.collections = [wiki, knots, knotsOld];
  expect(collectionsByLanguage()).toEqual(
    [
      [name('en'), [knots]],
      [name('fr'), [wiki]],
    ].sort(([a], [b]) => String(a).localeCompare(String(b))),
  );
});
