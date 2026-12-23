import { afterEach, expect, test } from 'vitest';
import { userEvent } from 'vitest/browser';
import { render } from 'vitest-browser-svelte';
import { route } from '../lib/router.svelte';
import type { Suggestion } from '../lib/types';
import { json, mockFetch, pending } from '../test/fetch';
import SearchBox from './SearchBox.svelte';

const suggest = 'GET /api/v1/suggest';
const bowline: Suggestion = {
  collection: 'knots_en_all',
  title: 'Bowline',
  path: 'Bowline',
  url: '/wiki/knots_en_all/Bowline',
};
const bend: Suggestion = {
  collection: 'knots_en_all',
  title: 'Sheet bend',
  path: 'Sheet_bend',
  url: '/wiki/knots_en_all/Sheet_bend',
  redirect_from: 'Becket bend',
};

afterEach(() => document.body.replaceChildren());

async function setup(
  props: Record<string, unknown> = {},
  routes: Record<string, unknown> = { [suggest]: { results: [bowline, bend] } },
) {
  const f = mockFetch(routes);
  const screen = await render(SearchBox, props);
  const input = screen.getByRole('combobox', { name: 'Search' });
  return { f, screen, input, list: screen.getByRole('listbox'), options: screen.getByRole('option') };
}

async function typeAndWait(s: Awaited<ReturnType<typeof setup>>, text: string) {
  await s.input.fill(text);
  await expect.element(s.list).toBeVisible();
}

test('suggests titles as you type', async () => {
  const s = await setup();
  await expect.element(s.input).toHaveAttribute('aria-expanded', 'false');
  await typeAndWait(s, 'bo');
  await expect.element(s.input).toHaveAttribute('aria-expanded', 'true');
  expect(s.options.elements().map((o) => o.textContent?.trim().replace(/\s+/g, ' '))).toEqual([
    'Bowline',
    'Sheet bend Becket bend',
  ]);
  expect(s.f.calls.map((c) => c.url)).toEqual(['/api/v1/suggest?q=bo&limit=8']);
});

test('suggests from one collection when given', async () => {
  const s = await setup({ collection: 'knots_en_all' });
  await typeAndWait(s, 'bo');
  expect(s.f.calls[0].url).toBe('/api/v1/suggest?q=bo&collection=knots_en_all&limit=8');
});

test('↑↓ choose a suggestion and Enter opens it', async () => {
  const s = await setup();
  await typeAndWait(s, 'bo');
  const [first, second] = s.options.elements();
  await userEvent.keyboard('{ArrowDown}');
  await expect.element(first).toHaveAttribute('aria-selected', 'true');
  await expect.element(s.input).toHaveAttribute('aria-activedescendant', first.id);
  await userEvent.keyboard('{ArrowDown}{ArrowDown}');
  await expect.element(first).toHaveAttribute('aria-selected', 'true');
  await userEvent.keyboard('{ArrowUp}');
  await expect.element(second).toHaveAttribute('aria-selected', 'true');
  await userEvent.keyboard('{ArrowUp}');
  await expect.element(first).toHaveAttribute('aria-selected', 'true');
  await userEvent.keyboard('{ArrowUp}{Enter}');
  expect(route.path).toBe('/wiki/knots_en_all/Sheet_bend');
  await expect.element(s.list).not.toBeInTheDocument();
  expect(document.activeElement).not.toBe(s.input.element());
});

test('clicking a suggestion opens it', async () => {
  const s = await setup();
  await typeAndWait(s, 'bo');
  await s.screen.getByRole('option', { name: 'Bowline' }).click();
  expect(route.path).toBe('/wiki/knots_en_all/Bowline');
  await expect.element(s.list).not.toBeInTheDocument();
});

test('Enter without a suggestion searches, in the collection when given', async () => {
  const s = await setup({ collection: 'knots_en_all' }, { [suggest]: pending });
  await s.input.fill('reef knot');
  await userEvent.keyboard('{Enter}');
  expect(route.path + route.search).toBe('/search?q=reef+knot&collection=knots_en_all');
  // the pending suggestions were cancelled and never open the list
  await new Promise((r) => setTimeout(r, 100));
  expect(s.list.query()).toBeNull();
});

test('Enter searches all collections without one', async () => {
  const s = await setup({}, { [suggest]: { results: [] } });
  await s.input.fill('reef');
  await userEvent.keyboard('{Enter}');
  expect(route.path + route.search).toBe('/search?q=reef');
});

test('Enter on blank text does nothing', async () => {
  const s = await setup();
  const before = route.path + route.search;
  await s.input.fill('  ');
  await userEvent.keyboard('{Enter}');
  expect(route.path + route.search).toBe(before);
  expect(s.f.calls).toHaveLength(0);
});

test('clearing the text closes the list', async () => {
  const s = await setup();
  await typeAndWait(s, 'bo');
  await s.input.fill('');
  await expect.element(s.list).not.toBeInTheDocument();
  expect(s.f.calls).toHaveLength(1);
});

test('Escape closes the list; other keys and arrows without suggestions do nothing', async () => {
  const s = await setup({}, { [suggest]: { results: [] } });
  await s.input.fill('zz');
  await expect.poll(() => s.f.calls.length).toBe(1);
  await userEvent.keyboard('{ArrowDown}{ArrowUp}{Shift}');
  await expect.element(s.input).toHaveAttribute('aria-expanded', 'false');
  mockFetch({ [suggest]: { results: [bowline] } });
  await typeAndWait(s, 'bo');
  await userEvent.keyboard('{ArrowDown}');
  await userEvent.keyboard('{Escape}');
  await expect.element(s.list).not.toBeInTheDocument();
  await expect.element(s.input).not.toHaveAttribute('aria-activedescendant');
});

test('closes on blur and reopens on focus', async () => {
  const s = await setup();
  await typeAndWait(s, 'bo');
  s.input.element().blur();
  await expect.element(s.list).not.toBeInTheDocument();
  await s.input.click();
  await expect.element(s.list).toBeVisible();
});

test('focus back before the list closes keeps it open', async () => {
  const s = await setup();
  await typeAndWait(s, 'bo');
  s.input.element().blur();
  (s.input.element() as HTMLInputElement).focus();
  await new Promise((r) => setTimeout(r, 200));
  await expect.element(s.list).toBeVisible();
});

test('a late answer stays closed once the box lost focus', async () => {
  let answer!: (v: unknown) => void;
  const s = await setup({}, { [suggest]: () => new Promise((r) => (answer = r)) });
  await s.input.fill('bo');
  await expect.poll(() => s.f.calls.length).toBe(1);
  s.input.element().blur();
  answer({ results: [bowline] });
  await new Promise((r) => setTimeout(r, 50));
  await expect.element(s.input).toHaveAttribute('aria-expanded', 'false');
  await s.input.click();
  await expect.element(s.list).toBeVisible();
});

test('newer typing cancels an older request, even one already answered', async () => {
  const answers: ((v: unknown) => void)[] = [];
  const s = await setup({}, { [suggest]: () => new Promise((r) => answers.push(r)) });
  await s.input.fill('b');
  await expect.poll(() => answers.length).toBe(1);
  // the answer arrives in the same tick as the next keystroke
  answers[0]({ results: [bend] });
  const input = s.input.element() as HTMLInputElement;
  input.value = 'bo';
  input.dispatchEvent(new Event('input', { bubbles: true }));
  await expect.poll(() => answers.length).toBe(2);
  await new Promise((r) => setTimeout(r, 50));
  expect(s.list.query()).toBeNull();
  answers[1]({ results: [bowline] });
  await expect.element(s.screen.getByRole('option', { name: 'Bowline' })).toBeVisible();
  expect(s.options.elements()).toHaveLength(1);
});

test('a failed request says so without opening the list, until the next one works', async () => {
  const s = await setup({}, { [suggest]: json({ error: 'busy' }, 503) });
  await s.input.fill('bo');
  await expect.poll(() => s.f.calls.length).toBe(1);
  await expect
    .element(s.screen.getByRole('status'))
    .toHaveTextContent('Couldn’t load suggestions. Press Enter to search.');
  await expect.element(s.input).toHaveAttribute('aria-expanded', 'false');
  mockFetch({ [suggest]: { results: [bowline] } });
  await typeAndWait(s, 'bow');
  await expect.element(s.screen.getByRole('status')).not.toBeInTheDocument();
});

test('shows the given value until it changes', async () => {
  const s = await setup({ value: 'knots', large: true });
  await expect.element(s.input).toHaveValue('knots');
  expect(s.screen.getByRole('search').element().classList.contains('large')).toBe(true);
  await s.input.fill('typed');
  await s.screen.rerender({ value: 'bends' });
  await expect.element(s.input).toHaveValue('bends');
  await expect.poll(() => s.f.calls.length).toBe(1);
});

test('autofocus', async () => {
  const s = await setup({ autofocus: true });
  await expect.element(s.input).toHaveFocus();
});

test('"/" focuses and selects the box from anywhere but text fields', async () => {
  const s = await setup({ value: 'bowline' });
  const input = s.input.element() as HTMLInputElement;
  await userEvent.keyboard('a{Control>}/{/Control}{Meta>}/{/Meta}');
  expect(document.activeElement).toBe(document.body);
  await userEvent.keyboard('/');
  expect(document.activeElement).toBe(input);
  expect([input.selectionStart, input.selectionEnd]).toEqual([0, 7]);

  const other = document.createElement('textarea');
  const editable = document.createElement('div');
  editable.contentEditable = 'true';
  document.body.append(other, editable);
  for (const el of [other, editable]) {
    el.focus();
    await userEvent.keyboard('/');
    expect(document.activeElement).toBe(el);
  }
  expect(other.value).toBe('/');
  expect(editable.textContent).toBe('/');
});

test('closing the box drops the suggestions it was waiting for', async () => {
  const s = await setup();
  await s.input.fill('bo');
  await s.screen.unmount();
  await new Promise((r) => setTimeout(r, 100));
  expect(s.f.calls).toHaveLength(0);
});

test('suggests what was typed, even if the value changes before the request', async () => {
  const s = await setup();
  await s.input.fill('bo');
  await s.screen.rerender({ value: 'knots' });
  await expect.poll(() => s.f.calls.length).toBe(1);
  expect(s.f.calls[0].url).toBe('/api/v1/suggest?q=bo&limit=8');
});
