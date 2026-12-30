import { content } from './api';
import { prefs } from './prefs.svelte';
import { Remote } from './remote.svelte';
import type { Pack } from './types';

/** The installed packs, each in its primary edition. */
export const library = new Remote<Pack[]>();

export const loadLibrary = () => library.run((signal) => content.packs(signal));

export const packs = () => library.data ?? [];

/** The date of a version: 2026-08 for wikipedia_en_all_maxi_2026-08, or 2026-08a if released again that month. */
export function versionDate(version: string): string {
  return /_(\d{4}-\d{2}[a-z]?)$/.exec(version)?.[1] ?? '';
}

export function findPack(name: string): Pack | undefined {
  return packs().find((p) => p.pack === name || p.version === name);
}

/** The pack searches use: the preference if installed, else the largest. */
export function defaultPack(): string {
  if (packs().some((p) => p.pack === prefs.default_pack)) return prefs.default_pack;
  return [...packs()].sort((a, b) => b.article_count - a.article_count)[0]?.pack ?? '';
}

const languages = new Intl.DisplayNames(undefined, { type: 'language' });

export function languageName(code: string): string {
  try {
    return languages.of(code) ?? code; // ZIM metadata uses ISO 639-3, which Intl knows
  } catch {
    return code; // several languages (eng,fra), or not a code
  }
}

/** The packs grouped by language. */
export function packsByLanguage(): [string, Pack[]][] {
  const groups = new Map<string, Pack[]>();
  for (const p of packs()) {
    const lang = languageName(p.language);
    groups.set(lang, [...(groups.get(lang) ?? []), p]);
  }
  return [...groups.entries()].sort(([a], [b]) => a.localeCompare(b));
}
