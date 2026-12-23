import { expect, test, vi } from 'vitest';
import { json, mockFetch } from '../test/fetch';
import { meFixture } from '../test/fixtures';
import { page } from './location';
import { loadSession, send, session, signOut } from './session.svelte';

test('loadSession signs in with the user', async () => {
  mockFetch({ 'GET /api/me': meFixture() });
  await loadSession();
  expect(session.status).toBe('success');
  expect(session.data?.name).toBe('Ada');
});

test('a 401 means signed out; other errors mean sign-in is unavailable', async () => {
  mockFetch({ 'GET /api/me': json({ error: 'no' }, 401) });
  await loadSession();
  expect(session.current).toEqual({ status: 'success', data: null });
  mockFetch({ 'GET /api/me': json({ error: 'down' }, 503) });
  await loadSession();
  expect(session.error?.message).toBe('down');
});

test('send adds the CSRF token and a JSON body', async () => {
  session.set(meFixture());
  const f = mockFetch({ 'PUT /x': { ok: true }, 'DELETE /x': json(null, 204) });
  expect(await send('PUT', '/x', { a: 1 })).toEqual({ ok: true });
  await send('DELETE', '/x');
  expect(f.calls[0]).toMatchObject({
    body: { a: 1 },
    headers: { 'x-csrf-token': 'csrf-1', 'content-type': 'application/json' },
  });
  expect(f.calls[1].headers).toEqual({ 'x-csrf-token': 'csrf-1' });
});

test('signOut goes where the server says, or home', async () => {
  const assign = vi.spyOn(page, 'assign').mockImplementation(() => {});
  mockFetch({ 'POST /auth/logout': { redirect: 'https://idp/logout' } });
  await signOut();
  expect(assign).toHaveBeenCalledWith('https://idp/logout');
  mockFetch({ 'POST /auth/logout': json(null, 204) });
  await signOut();
  expect(assign).toHaveBeenLastCalledWith('/');
});

test('signOut reports a failure and stays', async () => {
  const assign = vi.spyOn(page, 'assign').mockImplementation(() => {});
  mockFetch({ 'POST /auth/logout': json({ error: 'csrf' }, 403) });
  await expect(signOut()).rejects.toThrow('Couldn’t sign out. Reload the page and try again.');
  expect(assign).not.toHaveBeenCalled();
});
