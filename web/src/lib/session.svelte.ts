import { ApiError, request } from './api';
import { page } from './location';
import { Remote } from './remote.svelte';
import type { Me } from './types';

/** The signed-in user, or null when signed out. Signed out shows "Sign in";
 * a failure (sign-in not configured, or the provider is down) hides it. */
export const session = new Remote<Me | null>();

export const loadSession = () =>
  session.run(async (signal) => {
    try {
      return await request<Me>('/api/me', { cache: 'no-store', signal });
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) return null;
      throw err;
    }
  });

/** Sends a write with the CSRF token; the browser adds the Origin header. */
export function send<T = unknown>(method: string, url: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = { 'X-CSRF-Token': session.data?.csrf_token ?? '' };
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  return request<T>(url, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
}

export async function signOut(): Promise<void> {
  let res: { redirect?: string } | undefined;
  try {
    res = await send('POST', '/auth/logout');
  } catch {
    throw new Error('Couldn’t sign out. Reload the page and try again.');
  }
  page.assign(res?.redirect ?? '/');
}
