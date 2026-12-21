import { tick } from 'svelte';

// Client-side routing: the current location as reactive state.
export const route = $state({ path: location.pathname, search: location.search, hash: location.hash });

export type Section = 'home' | 'search' | 'collections' | 'developers' | 'reader' | 'me' | 'settings';

const under = (path: string, root: string) => path === root || path.startsWith(`${root}/`);

/** The app's pages: which section a path belongs to, or null for none. */
export function sectionOf(path: string): Section | null {
  if (path === '/') return 'home';
  if (path === '/search') return 'search';
  if (path === '/collections') return 'collections';
  if (path === '/developers') return 'developers';
  if (path.startsWith('/wiki/')) return 'reader';
  if (under(path, '/me')) return 'me';
  if (under(path, '/settings')) return 'settings';
  return null;
}

/** keepFocus is for changes within a page, like a filter: focus stays where it is. */
export function navigate(to: string, opts: { replace?: boolean; keepFocus?: boolean } = {}) {
  const url = new URL(to, location.href);
  if (url.href === location.href && !opts.replace) return;
  if (opts.replace) history.replaceState(null, '', url);
  else history.pushState(null, '', url);
  sync();
  if (!url.hash) scrollTo(0, 0);
  if (!opts.keepFocus) void pageChanged();
}

/** Back and forward: a page change unless only the hash moved. */
export function popped() {
  const page = route.path + route.search;
  sync();
  if (route.path + route.search !== page) void pageChanged();
}

/** What the page-change announcer says: the new page's title. */
export const announcer = $state({ text: '' });

/**
 * Once the new page renders, moves focus to <main>, so Tab continues from
 * the page rather than from the link that was followed, and announces the
 * page's title. Focus stays if the page focused something itself (Home's
 * search box).
 */
async function pageChanged() {
  const before = document.activeElement;
  await tick();
  const main = document.querySelector('main');
  const now = document.activeElement;
  if (main && !(now !== before && main.contains(now))) main.focus({ preventScroll: true });
  announcer.text = document.title;
}

export function sync() {
  route.path = location.pathname;
  route.search = location.search;
  route.hash = location.hash;
}

export function param(name: string): string {
  return new URLSearchParams(route.search).get(name) ?? '';
}

/** Where sign-in returns to: the current page. */
export function loginURL(): string {
  return `/auth/login?rd=${encodeURIComponent(route.path + route.search)}`;
}
