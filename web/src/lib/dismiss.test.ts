import { afterEach, expect, test } from 'vitest';
import { userEvent } from 'vitest/browser';
import { dismissible } from './dismiss';

let cleanup: (() => void) | void;
afterEach(() => {
  cleanup?.();
  document.body.replaceChildren();
});

function setup() {
  document.body.innerHTML = `
    <details><summary>Menu</summary><a href="#a">Inside</a></details>
    <button>Outside</button>`;
  const details = document.querySelector('details')!;
  cleanup = dismissible(details);
  return {
    details,
    summary: details.querySelector('summary')!,
    inside: details.querySelector('a')!,
    outside: document.querySelector('button')!,
  };
}

test('Escape closes it and focuses the summary', async () => {
  const { details, summary, inside } = setup();
  details.open = true;
  inside.focus();
  await userEvent.keyboard('{Escape}');
  expect(details.open).toBe(false);
  expect(document.activeElement).toBe(summary);
});

test('Escape does nothing when closed', async () => {
  const { details, summary } = setup();
  summary.focus();
  const escape = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true });
  summary.dispatchEvent(escape);
  expect(details.open).toBe(false);
  expect(escape.defaultPrevented).toBe(false);
});

test('a click outside closes it; inside doesn’t', async () => {
  const { details, inside, outside } = setup();
  details.open = true;
  inside.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }));
  expect(details.open).toBe(true);
  outside.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }));
  expect(details.open).toBe(false);
});

test('focus leaving closes it', () => {
  const { details, inside, outside } = setup();
  details.open = true;
  inside.focus();
  outside.focus();
  expect(details.open).toBe(false);
});

test('the cleanup removes the listeners', () => {
  const { details, outside } = setup();
  cleanup?.();
  cleanup = undefined;
  details.open = true;
  outside.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }));
  expect(details.open).toBe(true);
});
