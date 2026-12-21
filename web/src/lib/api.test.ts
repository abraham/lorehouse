import { describe, expect, test, vi } from 'vitest';
import { json, mockFetch, pending } from '../test/fetch';
import {
  ApiError,
  articleURL,
  content,
  escapePath,
  formatDate,
  formatTime,
  parseWikiPath,
  prefetchArticle,
  request,
  wikiURL,
} from './api';

describe('request', () => {
  test('returns the JSON body', async () => {
    mockFetch({ 'GET /x': { a: 1 } });
    expect(await request('/x')).toEqual({ a: 1 });
  });

  test('returns undefined for 204', async () => {
    mockFetch({ 'POST /x': json(null, 204) });
    expect(await request('/x', { method: 'POST' })).toBeUndefined();
  });

  test('throws the server’s error message with the status', async () => {
    mockFetch({ 'GET /x': json({ error: 'nope' }, 403) });
    const err = await request('/x').catch((e) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).toMatchObject({ status: 403, message: 'nope' });
  });

  test('falls back to the status text when the body isn’t JSON', async () => {
    mockFetch({ 'GET /x': new Response('oops', { status: 502, statusText: 'Bad Gateway' }) });
    await expect(request('/x')).rejects.toMatchObject({ status: 502, message: 'Bad Gateway' });
  });

  test('falls back to the status when there is no status text', async () => {
    mockFetch({ 'GET /x': new Response('oops', { status: 500 }) });
    await expect(request('/x')).rejects.toMatchObject({ message: 'Error 500' });
  });
});

describe('paths', () => {
  test('escapePath escapes each segment and keeps slashes', () => {
    expect(escapePath('a b/c?d#e')).toBe('a%20b/c%3Fd%23e');
  });

  test('wikiURL and articleURL', () => {
    expect(wikiURL('knots en', 'A/B c')).toBe('/wiki/knots%20en/A/B%20c');
    expect(wikiURL('knots en')).toBe('/wiki/knots%20en'); // the main page
    expect(articleURL('knots', 'A/B c')).toBe('/api/v1/article/knots/A/B%20c');
  });

  test('parseWikiPath splits and decodes', () => {
    expect(parseWikiPath('/wiki/knots%20en/A/B%20c')).toEqual({ collection: 'knots en', path: 'A/B c' });
    expect(parseWikiPath('/wiki/knots')).toEqual({ collection: 'knots', path: '' }); // the main page
    expect(parseWikiPath('/wiki/knots/')).toEqual({ collection: 'knots', path: '' });
    expect(parseWikiPath('/wiki/')).toBeNull();
    expect(parseWikiPath('/search')).toBeNull();
    expect(parseWikiPath('/wiki/knots/%E0%A4%A')).toBeNull();
  });
});

describe('content', () => {
  test('builds each endpoint’s query, leaving out empty parameters', async () => {
    const f = mockFetch({
      'GET /api/v1/collections': { collections: [{ collection: 'b' }] },
      'GET /api/v1/suggest': { results: [{ title: 't' }] },
      'GET /api/v1/search': { total: 0, results: [] },
      'GET /api/v1/article/k/P': { title: 'P' },
      'GET /api/v1/random': { url: '/wiki/k/R' },
    });
    expect(await content.collections()).toEqual([{ collection: 'b' }]);
    expect(await content.suggest('bo', undefined, 8)).toEqual([{ title: 't' }]);
    await content.search('bo', 'k', 20, 10);
    expect(await content.article('k', 'P')).toEqual({ title: 'P' });
    await content.random();
    await content.random('k');
    expect(f.calls.map((c) => c.url)).toEqual([
      '/api/v1/collections',
      '/api/v1/suggest?q=bo&limit=8',
      '/api/v1/search?q=bo&collection=k&start=20&count=10',
      '/api/v1/article/k/P',
      '/api/v1/random',
      '/api/v1/random?collection=k',
    ]);
  });
});

// prefetchArticle keeps module state (what was fetched, how many run, a
// pause), so each test uses its own articles and waits for its fetches.
describe('prefetchArticle', () => {
  const settle = () => new Promise((r) => setTimeout(r, 10));

  test('fetches an article once, in the prefetch bucket', async () => {
    const f = mockFetch({ 'GET /api/v1/article/k/One': 'body' });
    prefetchArticle('/wiki/k/One');
    prefetchArticle('/wiki/k/One');
    await settle();
    expect(f.calls).toHaveLength(1);
    expect(f.calls[0].headers).toMatchObject({ purpose: 'prefetch' });
  });

  test('ignores links that aren’t articles', () => {
    const f = mockFetch();
    prefetchArticle('/search?q=x');
    expect(f.calls).toHaveLength(0);
  });

  test('a failed prefetch can be tried again', async () => {
    const f = mockFetch({ 'GET /api/v1/article/k/Fails': json({}, 500) });
    prefetchArticle('/wiki/k/Fails');
    await settle();
    prefetchArticle('/wiki/k/Fails');
    await settle();
    expect(f.calls).toHaveLength(2);
  });

  test('a network error can be tried again', async () => {
    const f = mockFetch({ 'GET /api/v1/article/k/Offline': () => Promise.reject(new TypeError('offline')) });
    prefetchArticle('/wiki/k/Offline');
    await settle();
    prefetchArticle('/wiki/k/Offline');
    await settle();
    expect(f.calls).toHaveLength(2);
  });

  test('a 429 pauses prefetching for Retry-After', async () => {
    // A clock a minute behind, so the pause is over when the real one returns.
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(Date.now() - 60_000);
    const f = mockFetch({
      'GET /api/v1/article/k/Busy': json({}, 429, { 'Retry-After': '30' }),
      'GET /api/v1/article/k/Later': 'body',
    });
    prefetchArticle('/wiki/k/Busy');
    await settle();
    prefetchArticle('/wiki/k/Later');
    expect(f.calls).toHaveLength(1);
    vi.setSystemTime(Date.now() + 31_000);
    prefetchArticle('/wiki/k/Later');
    await settle();
    expect(f.calls.map((c) => c.url)).toEqual(['/api/v1/article/k/Busy', '/api/v1/article/k/Later']);
  });

  // Last: these two never finish.
  test('runs at most two at once', async () => {
    const f = mockFetch({ 'GET /api/v1/article/k/A': pending, 'GET /api/v1/article/k/B': pending });
    prefetchArticle('/wiki/k/A');
    prefetchArticle('/wiki/k/B');
    prefetchArticle('/wiki/k/C');
    await settle();
    expect(f.calls.map((c) => c.url)).toEqual(['/api/v1/article/k/A', '/api/v1/article/k/B']);
  });
});

test('formatDate and formatTime render local dates', () => {
  const t = new Date(2026, 9, 5, 14, 7).getTime() / 1000;
  expect(formatDate(t)).toBe(
    new Date(t * 1000).toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' }),
  );
  expect(formatTime(t)).toMatch(/07/);
});
