import { expect, test, vi } from 'vitest';
import { loginURL, navigate, param, route, sectionOf, sync } from './router.svelte';

test('sectionOf maps paths to the app’s pages', () => {
  expect(sectionOf('/')).toBe('home');
  expect(sectionOf('/search')).toBe('search');
  expect(sectionOf('/collections')).toBe('collections');
  expect(sectionOf('/developers')).toBe('developers');
  expect(sectionOf('/wiki/k/Bowline')).toBe('reader');
  expect(sectionOf('/me')).toBe('me');
  expect(sectionOf('/me/history')).toBe('me');
  expect(sectionOf('/settings')).toBe('settings');
  expect(sectionOf('/settings/logs')).toBe('settings');
  expect(sectionOf('/meow')).toBeNull();
  expect(sectionOf('/settingsx')).toBeNull();
  expect(sectionOf('/api/v1/collections')).toBeNull();
});

// history.length is shared with the other test frames, so count calls instead.
test('navigate pushes a new entry and updates the route', () => {
  const push = vi.spyOn(history, 'pushState');
  navigate('/search?q=knots#top');
  expect(location.pathname).toBe('/search');
  expect(route).toEqual({ path: '/search', search: '?q=knots', hash: '#top' });
  expect(param('q')).toBe('knots');
  expect(param('missing')).toBe('');
  expect(push).toHaveBeenCalledOnce();
});

test('navigate scrolls to the top unless there is a hash', () => {
  const scroll = vi.spyOn(window, 'scrollTo').mockImplementation(() => {});
  navigate('/me');
  expect(scroll).toHaveBeenCalledWith(0, 0);
  scroll.mockClear();
  navigate('/me#x');
  expect(scroll).not.toHaveBeenCalled();
});

test('navigating to the current URL adds no entry; replace swaps it', () => {
  navigate('/me');
  const push = vi.spyOn(history, 'pushState');
  const replace = vi.spyOn(history, 'replaceState');
  navigate('/me');
  expect(push).not.toHaveBeenCalled();
  navigate('/me/history', { replace: true });
  expect(push).not.toHaveBeenCalled();
  expect(replace).toHaveBeenCalledOnce();
  expect(route.path).toBe('/me/history');
});

test('sync reads the location', () => {
  history.pushState(null, '', '/wiki/k/A?x=1#h');
  sync();
  expect(route).toEqual({ path: '/wiki/k/A', search: '?x=1', hash: '#h' });
});

test('loginURL returns to the current page', () => {
  navigate('/search?q=a b');
  expect(loginURL()).toBe('/auth/login?rd=%2Fsearch%3Fq%3Da%2520b');
});
