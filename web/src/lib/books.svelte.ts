import { content } from './api';
import { prefs } from './prefs.svelte';
import type { Book } from './types';

export const library = $state<{ books: Book[]; loaded: boolean; error: string }>({
  books: [],
  loaded: false,
  error: '',
});

export async function loadBooks() {
  try {
    library.books = await content.books();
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

/** The name clients use for a book: its alias when it's the newest version. */
export function bookName(b: Book): string {
  return b.alias || b.book;
}

/** The newest version of every pack. */
export function currentBooks(): Book[] {
  return library.books.filter((b) => b.latest);
}

export function findBook(name: string): Book | undefined {
  return library.books.find((b) => b.book === name || b.alias === name);
}

/** Every installed version of a book's pack, newest first. */
export function versionsOf(name: string): Book[] {
  const pack = packName(findBook(name)?.book ?? name);
  return library.books.filter((b) => packName(b.book) === pack).sort((a, b) => b.book.localeCompare(a.book));
}

/** The book searches use: the preference if installed, else the largest. */
export function defaultBook(): string {
  const current = currentBooks();
  const pref = current.find((b) => bookName(b) === prefs.default_book);
  if (pref) return bookName(pref);
  const largest = [...current].sort((a, b) => b.article_count - a.article_count)[0];
  return largest ? bookName(largest) : '';
}

const languages = new Intl.DisplayNames(undefined, { type: 'language' });

export function languageName(code: string): string {
  try {
    return languages.of(code.length === 3 ? (iso3to1[code] ?? code) : code) ?? code;
  } catch {
    return code;
  }
}

// ZIM metadata uses ISO 639-3; Intl knows the common two-letter codes best.
const iso3to1: Record<string, string> = {
  eng: 'en',
  fra: 'fr',
  deu: 'de',
  spa: 'es',
  ita: 'it',
  por: 'pt',
  nld: 'nl',
  rus: 'ru',
  zho: 'zh',
  jpn: 'ja',
  kor: 'ko',
  ara: 'ar',
  hin: 'hi',
  pol: 'pl',
  swe: 'sv',
  tur: 'tr',
  ukr: 'uk',
  ces: 'cs',
  fin: 'fi',
  dan: 'da',
  nor: 'no',
  ell: 'el',
  heb: 'he',
  hun: 'hu',
  ron: 'ro',
  vie: 'vi',
  ind: 'id',
  fas: 'fa',
  cat: 'ca',
  epo: 'eo',
};

/** Current books grouped by language, for pickers. */
export function booksByLanguage(): [string, Book[]][] {
  const groups = new Map<string, Book[]>();
  for (const b of currentBooks()) {
    const lang = languageName(b.language);
    groups.set(lang, [...(groups.get(lang) ?? []), b]);
  }
  return [...groups.entries()].sort(([a], [b]) => a.localeCompare(b));
}
