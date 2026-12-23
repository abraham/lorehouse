import { expect, test } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { prefs, prefsSync } from '../lib/prefs.svelte';
import { session } from '../lib/session.svelte';
import { json, mockFetch } from '../test/fetch';
import { meFixture } from '../test/fixtures';
import DisplayMenu from './DisplayMenu.svelte';

async function setup() {
  const screen = await render(DisplayMenu);
  await screen.getByLabelText('Display settings').click();
  return {
    screen,
    theme: screen.getByRole('combobox', { name: 'Theme' }),
    width: screen.getByRole('combobox', { name: 'Width' }),
    smaller: screen.getByRole('button', { name: 'Smaller text' }),
    larger: screen.getByRole('button', { name: 'Larger text' }),
    size: screen.getByRole('group', { name: 'Text size' }),
  };
}

const stored = () => JSON.parse(localStorage.getItem('lorehouse.prefs') ?? '{}');

test('shows and saves the theme and width on this device', async () => {
  const f = mockFetch();
  const { theme, width } = await setup();
  await expect.element(theme).toHaveValue('system');
  await expect.element(width).toHaveValue('normal');
  await theme.selectOptions('dark');
  await width.selectOptions('wide');
  expect(prefs).toMatchObject({ theme: 'dark', width: 'wide' });
  expect(stored()).toMatchObject({ theme: 'dark', width: 'wide' });
  expect(f.calls).toHaveLength(0);
});

test('steps the text size between 14 and 24', async () => {
  const { smaller, larger, size } = await setup();
  await expect.element(size).toMatchTextContent(/\b18\b/);
  await larger.click();
  await expect.element(size).toMatchTextContent(/\b19\b/);
  prefs.font_size = 24;
  await larger.click();
  await expect.element(size).toMatchTextContent(/\b24\b/);
  prefs.font_size = 15;
  await smaller.click();
  await smaller.click();
  await expect.element(size).toMatchTextContent(/\b14\b/);
  expect(stored().font_size).toBe(14);
});

test('clicking the text size’s name changes nothing', async () => {
  const { screen, size } = await setup();
  await screen.getByText('Text size', { exact: true }).click();
  await expect.element(size).toMatchTextContent(/\b18\b/);
  expect(prefs.font_size).toBe(18);
});

test('syncs changes when signed in', async () => {
  session.set(meFixture());
  const f = mockFetch({ 'PUT /api/me/preferences': json(null, 204) });
  const { larger } = await setup();
  await larger.click();
  await expect.poll(() => f.to('PUT', '/api/me/preferences')[0]?.body).toMatchObject({ font_size: 19 });
  await expect.poll(() => prefsSync.status).toBe('success');
});

test('says when a change didn’t sync', async () => {
  session.set(meFixture());
  mockFetch({ 'PUT /api/me/preferences': json({ error: 'busy' }, 503) });
  const { screen, larger } = await setup();
  await larger.click();
  await expect.element(screen.getByRole('alert')).toHaveTextContent('Saved on this device only: syncing failed.');
  expect(prefs.font_size).toBe(19);
});
