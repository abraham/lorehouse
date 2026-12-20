import { afterEach, expect, test } from 'vitest';
import { page } from 'vitest/browser';
import { render } from 'vitest-browser-svelte';
import Toc from './Toc.svelte';

const headings = [
  { id: 'History', title: 'History', level: 2 },
  { id: 'Tying it', title: 'Tying it', level: 3 },
];

afterEach(() => page.viewport(414, 896));

test('links every heading, indented by level', async () => {
  await page.viewport(1200, 800);
  const screen = await render(Toc, { headings });
  const link = screen.getByRole('link', { name: 'Tying it' });
  await expect.element(link).toHaveAttribute('href', '#Tying%20it');
  expect(link.element().parentElement?.className).toContain('level-3');
  await expect.element(screen.getByRole('link', { name: 'History' })).toHaveAttribute('href', '#History');
});

test('collapsed on narrow screens, open on wide ones', async () => {
  await page.viewport(800, 800);
  const screen = await render(Toc, { headings });
  const details = screen.getByRole('group');
  await expect.element(details).not.toHaveAttribute('open');
  expect(screen.getByRole('link', { name: 'History' }).query()).toBeNull();
  await page.viewport(1200, 800);
  await expect.element(details).toHaveAttribute('open');
  await expect.element(screen.getByRole('link', { name: 'History' })).toBeVisible();
});
