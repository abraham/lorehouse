// Client-side routing: the current location as reactive state.
export const route = $state({ path: location.pathname, search: location.search, hash: location.hash });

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
