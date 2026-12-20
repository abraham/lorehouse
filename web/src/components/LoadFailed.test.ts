import { expect, test, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from '../lib/location';
import LoadFailed from './LoadFailed.svelte';

test('explains the failure and reloads', async () => {
  const reload = vi.spyOn(page, 'reload').mockImplementation(() => {});
  const screen = await render(LoadFailed, { error: new Error('Failed to fetch dynamically imported module') });
  await expect.element(screen.getByRole('alert')).toMatchTextContent(/This page didn’t load/);
  await expect.element(screen.getByText('Failed to fetch dynamically imported module')).toBeVisible();
  await screen.getByRole('button', { name: 'Reload' }).click();
  expect(reload).toHaveBeenCalledOnce();
});

test('shows a non-Error reason as text', async () => {
  const screen = await render(LoadFailed, { error: 'offline' });
  await expect.element(screen.getByText('offline')).toBeVisible();
});
