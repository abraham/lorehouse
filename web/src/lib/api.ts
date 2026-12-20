import type { Article, ArticleRef, Book, SearchResults, Suggestion } from './types';

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
  ) {
    super(message);
  }
}

export async function request<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, init);
  if (!res.ok) {
    let message = res.statusText || `Error ${res.status}`;
    try {
      message = (await res.json()).error ?? message;
    } catch {
      // not JSON
    }
    throw new ApiError(res.status, message);
  }
  if (res.status === 204) return undefined as T;
  return res.json() as Promise<T>;
}

/** Escapes each segment of a ZIM path, keeping the slashes. */
export function escapePath(path: string): string {
  return path.split('/').map(encodeURIComponent).join('/');
}

export function wikiURL(book: string, path: string): string {
  return `/wiki/${encodeURIComponent(book)}/${escapePath(path)}`;
}

export function articleURL(book: string, path: string): string {
  return `/api/v1/article/${encodeURIComponent(book)}/${escapePath(path)}`;
}

/** Splits a reader URL path, /wiki/{book}/{path…}, into its parts. */
export function parseWikiPath(pathname: string): { book: string; path: string } | null {
  const m = /^\/wiki\/([^/]+)\/(.+)$/.exec(pathname);
  if (!m) return null;
  try {
    return { book: decodeURIComponent(m[1]), path: m[2].split('/').map(decodeURIComponent).join('/') };
  } catch {
    return null;
  }
}

function query(params: Record<string, string | number | undefined>): string {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== '') q.set(k, String(v));
  return q.toString();
}

export const content = {
  books: () => request<{ books: Book[] }>('/api/v1/books').then((r) => r.books),
  suggest: (q: string, book: string | undefined, limit: number, signal?: AbortSignal) =>
    request<{ results: Suggestion[] }>(`/api/v1/suggest?${query({ q, book, limit })}`, { signal }).then(
      (r) => r.results,
    ),
  search: (q: string, book: string, start: number, count: number, signal?: AbortSignal) =>
    request<SearchResults>(`/api/v1/search?${query({ q, book, start, count })}`, { signal }),
  article: (book: string, path: string, signal?: AbortSignal) => request<Article>(articleURL(book, path), { signal }),
  random: (book?: string) => request<ArticleRef>(`/api/v1/random?${query({ book })}`, { cache: 'no-store' }),
};

const prefetched = new Set<string>();
const maxPrefetching = 2;
let prefetching = 0;
let prefetchPausedUntil = 0;

/**
 * Warms the HTTP cache for an article when its link is hovered. At most two
 * run at once, and a 429 pauses them for the Retry-After time. The Purpose
 * header puts them in their own rate-limit bucket, so prefetching never uses
 * up the allowance a click needs.
 */
export function prefetchArticle(href: string) {
  if (prefetching >= maxPrefetching || Date.now() < prefetchPausedUntil) return;
  const parts = parseWikiPath(new URL(href, location.href).pathname);
  if (!parts) return;
  const url = articleURL(parts.book, parts.path);
  if (prefetched.has(url) || prefetched.size > 200) return;
  prefetched.add(url);
  prefetching++;
  fetch(url, { priority: 'low', headers: { Purpose: 'prefetch' } } as RequestInit)
    .then(async (res) => {
      if (res.ok) {
        await res.arrayBuffer(); // read it all, so the browser caches the whole response
        return;
      }
      prefetched.delete(url);
      if (res.status === 429) prefetchPausedUntil = Date.now() + (Number(res.headers.get('Retry-After')) || 10) * 1000;
    })
    .catch(() => prefetched.delete(url))
    .finally(() => prefetching--);
}

export function formatDate(unix: number): string {
  return new Date(unix * 1000).toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' });
}

export function formatTime(unix: number): string {
  return new Date(unix * 1000).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });
}
