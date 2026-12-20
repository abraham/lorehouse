import { vi } from 'vitest';

export type Call = { method: string; url: string; body: unknown; headers: Record<string, string> };
type Handler = (call: Call) => unknown;

/** A JSON response. */
export function json(body: unknown, status = 200, headers: Record<string, string> = {}): Response {
  if (status === 204) return new Response(null, { status });
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json', ...headers } });
}

/** A request that never answers until it is aborted. */
export const pending = () => new Promise<never>(() => {});

/**
 * Replaces fetch. Routes are keyed "METHOD /path" or "METHOD /path?query"
 * (the exact query wins). A value is a JSON body, a Response, or a function
 * of the call returning either. Unknown routes answer 404. Aborting a
 * request rejects it, as fetch does.
 */
export function mockFetch(routes: Record<string, unknown> = {}) {
  const calls: Call[] = [];
  const fn = vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
    const url = new URL(input instanceof Request ? input.url : String(input), location.href);
    const method = (init.method ?? 'GET').toUpperCase();
    const headers = Object.fromEntries(new Headers(init.headers).entries());
    const body = typeof init.body === 'string' ? JSON.parse(init.body) : undefined;
    const call = { method, url: url.pathname + url.search, body, headers };
    calls.push(call);
    init.signal?.throwIfAborted();
    const route = routes[`${method} ${url.pathname}${url.search}`] ?? routes[`${method} ${url.pathname}`];
    if (route === undefined) return json({ error: `no route for ${method} ${call.url}` }, 404);
    const answer = Promise.resolve(typeof route === 'function' ? (route as Handler)(call) : route);
    const aborted = new Promise<never>((_, reject) =>
      init.signal?.addEventListener('abort', () => reject(init.signal?.reason)),
    );
    const value = await Promise.race([answer, aborted]);
    return value instanceof Response ? value : json(value);
  });
  vi.stubGlobal('fetch', fn);
  return {
    fn,
    calls,
    /** The calls to one method and path, any query. */
    to: (method: string, path: string) => calls.filter((c) => c.method === method && c.url.split('?')[0] === path),
  };
}
