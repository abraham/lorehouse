import { ApiError, request } from './api';
import { page } from './location';
import type { Me } from './types';

// signed-out shows "Sign in"; unavailable (sign-in not configured, or the
// provider is down) hides it.
export const session = $state<{ status: 'checking' | 'signed-in' | 'signed-out' | 'unavailable'; me: Me | null }>({
  status: 'checking',
  me: null,
});

export async function loadSession() {
  try {
    session.me = await request<Me>('/api/me', { cache: 'no-store' });
    session.status = 'signed-in';
  } catch (err) {
    session.me = null;
    session.status = err instanceof ApiError && err.status === 401 ? 'signed-out' : 'unavailable';
  }
}

/** Sends a write with the CSRF token; the browser adds the Origin header. */
export function send<T = unknown>(method: string, url: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = { 'X-CSRF-Token': session.me?.csrf_token ?? '' };
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  return request<T>(url, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
}

export async function signOut(): Promise<boolean> {
  try {
    const res = await send<{ redirect?: string }>('POST', '/auth/logout');
    page.assign(res?.redirect ?? '/');
    return true;
  } catch {
    return false;
  }
}
