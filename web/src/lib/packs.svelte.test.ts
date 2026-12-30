import { expect, test } from 'vitest';
import { json, mockFetch } from '../test/fetch';
import { packFixture } from '../test/fixtures';
import {
  defaultPack,
  findPack,
  languageName,
  library,
  loadLibrary,
  packs,
  packsByLanguage,
  versionDate,
} from './packs.svelte';
import { prefs } from './prefs.svelte';

const knots = packFixture();
const wiki = packFixture({
  pack: 'wiki_fr_all',
  version: 'wiki_fr_all_2026-09',
  title: 'Wiki',
  language: 'fra',
  article_count: 900,
});

test('loadLibrary fills the library, or records the error', async () => {
  mockFetch({ 'GET /api/v1/packs': { packs: [knots] } });
  await loadLibrary();
  expect(library.current).toEqual({ status: 'success', data: [knots] });
  mockFetch({ 'GET /api/v1/packs': json({ error: 'down' }, 503) });
  await loadLibrary();
  expect(library.current).toMatchObject({ status: 'failure', data: [knots] });
  expect(library.error?.message).toBe('down');
});

test('finding packs, by name or primary edition', () => {
  expect(packs()).toEqual([]);
  library.set([knots, wiki]);
  expect(packs()).toEqual([knots, wiki]);
  expect(findPack('knots_en_all')).toEqual(knots);
  expect(findPack('knots_en_all_2026-10')).toEqual(knots);
  expect(findPack('knots_en_all_2026-08')).toBeUndefined();
  expect(versionDate('knots_en_all_2026-10')).toBe('2026-10');
  expect(versionDate('knots_en_all_2026-10b')).toBe('2026-10b');
  expect(versionDate('knots_en_all')).toBe('');
});

test('defaultPack is the preference if installed, else the largest', () => {
  expect(defaultPack()).toBe('');
  library.set([knots, wiki]);
  expect(defaultPack()).toBe('wiki_fr_all');
  prefs.default_pack = 'knots_en_all';
  expect(defaultPack()).toBe('knots_en_all');
  prefs.default_pack = 'gone_en_all';
  expect(defaultPack()).toBe('wiki_fr_all');
});

test('languages are named from ISO 639-3 codes', () => {
  const name = (code: string) => new Intl.DisplayNames(undefined, { type: 'language' }).of(code);
  expect(languageName('eng')).toBe(name('en'));
  expect(languageName('eng,fra')).toBe('eng,fra');
  library.set([wiki, knots]);
  expect(packsByLanguage()).toEqual(
    [
      [name('en'), [knots]],
      [name('fr'), [wiki]],
    ].sort(([a], [b]) => String(a).localeCompare(String(b))),
  );
});
