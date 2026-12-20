import { expect, test } from 'vitest';
import { render } from 'vitest-browser-svelte';
import NotFound from './NotFound.svelte';

test('says so and links home', async () => {
  const screen = await render(NotFound);
  await expect.element(screen.getByRole('heading', { name: 'Page not found' })).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Go to the home page' })).toHaveAttribute('href', '/');
  expect(document.title).toBe('Not found – Lorehouse');
});
