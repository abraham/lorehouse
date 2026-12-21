import { tick } from 'svelte';
import { afterEach, expect, test, vi } from 'vitest';
import { announcer, loginURL, navigate, param, popped, route, sectionOf, sync } from './router.svelte';

const added: Element[] = [];
const title = document.title;
afterEach(() => {
  added.splice(0).forEach((el) => el.remove());
  document.title = title;
});

/** A <main> holding a text field, and a button outside it with focus. */
function page() {
  const main = document.createElement('main');
  main.tabIndex = -1;
  const field = document.createElement('input');
  main.append(field);
  const button = document.createElement('button');
  document.body.append(button, main);
  added.push(button, main);
  button.focus();
  return { main, field, button };
}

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

test('a page change focuses <main> and announces the new title', async () => {
  const { main } = page();
  document.title = 'Collections – Lorehouse';
  navigate('/collections');
  await expect.poll(() => document.activeElement).toBe(main);
  expect(announcer.text).toBe('Collections – Lorehouse');
});

test('focus stays where the new page put it', async () => {
  const { field } = page();
  navigate('/');
  field.focus(); // as Home's search box focuses itself
  await tick();
  await tick();
  expect(document.activeElement).toBe(field);
  expect(announcer.text).toBe(document.title);
});

test('keepFocus changes the URL without moving focus or announcing', async () => {
  const { button } = page();
  navigate('/search?q=knot', { keepFocus: true });
  await tick();
  await tick();
  expect(document.activeElement).toBe(button);
  expect(announcer.text).toBe('');
});

test('back and forward are page changes, unless only the hash moved', async () => {
  const { main, button } = page();
  navigate('/search?q=a', { keepFocus: true });
  history.pushState(null, '', '/search?q=a#x');
  popped();
  await tick();
  await tick();
  expect(route.hash).toBe('#x');
  expect(document.activeElement).toBe(button);
  expect(announcer.text).toBe('');
  history.pushState(null, '', '/search?q=b');
  popped();
  await expect.poll(() => document.activeElement).toBe(main);
  expect(route.search).toBe('?q=b');
});
