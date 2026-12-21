import { content } from './api';
import { prefs } from './prefs.svelte';
import type { Collection } from './types';

export const library = $state<{ collections: Collection[]; loaded: boolean; error: string }>({
  collections: [],
  loaded: false,
  error: '',
});

export async function loadCollections() {
  try {
    library.collections = await content.collections();
    library.error = '';
  } catch (err) {
    library.error = err instanceof Error ? err.message : String(err);
  }
  library.loaded = true;
}

const dated = /^(.+)_(\d{4}-\d{2})$/;

/** The undated name of a pack: wikipedia_en_all_maxi for wikipedia_en_all_maxi_2026-08. */
export function packName(name: string): string {
  return dated.exec(name)?.[1] ?? name;
}

export function versionDate(name: string): string {
  return dated.exec(name)?.[2] ?? '';
}

/** The name clients use for a collection: its alias when it's the newest version. */
export function collectionName(b: Collection): string {
  return b.alias || b.collection;
}

/** The newest version of every pack. */
export function currentCollections(): Collection[] {
  return library.collections.filter((b) => b.latest);
}

export function findCollection(name: string): Collection | undefined {
  return library.collections.find((b) => b.collection === name || b.alias === name);
}

/** Every installed version of a collection's pack, newest first. */
export function versionsOf(name: string): Collection[] {
  const pack = packName(findCollection(name)?.collection ?? name);
  return library.collections
    .filter((b) => packName(b.collection) === pack)
    .sort((a, b) => b.collection.localeCompare(a.collection));
}

/** The collection searches use: the preference if installed, else the largest. */
export function defaultCollection(): string {
  const current = currentCollections();
  const pref = current.find((b) => collectionName(b) === prefs.default_collection);
  if (pref) return collectionName(pref);
  const largest = [...current].sort((a, b) => b.article_count - a.article_count)[0];
  return largest ? collectionName(largest) : '';
}

const languages = new Intl.DisplayNames(undefined, { type: 'language' });

export function languageName(code: string): string {
  try {
    return languages.of(code) ?? code; // ZIM metadata uses ISO 639-3, which Intl knows
  } catch {
    return code; // several languages (eng,fra), or not a code
  }
}

/** Current collections grouped by language, for pickers. */
export function collectionsByLanguage(): [string, Collection[]][] {
  const groups = new Map<string, Collection[]>();
  for (const b of currentCollections()) {
    const lang = languageName(b.language);
    groups.set(lang, [...(groups.get(lang) ?? []), b]);
  }
  return [...groups.entries()].sort(([a], [b]) => a.localeCompare(b));
}
