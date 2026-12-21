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

export function navigate(to: string, opts: { replace?: boolean } = {}) {
  const url = new URL(to, location.href);
  if (url.href === location.href && !opts.replace) return;
  if (opts.replace) history.replaceState(null, '', url);
  else history.pushState(null, '', url);
  sync();
  if (!url.hash) scrollTo(0, 0);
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
