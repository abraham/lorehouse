import { expect, test } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { library } from '../lib/collections.svelte';
import { collectionFixture } from '../test/fixtures';
import Collections from './Collections.svelte';

const english = (name: string) => new Intl.DisplayNames(undefined, { type: 'language' }).of(name);

test('waits for the library', async () => {
  const screen = await render(Collections);
  await expect.element(screen.getByText('Loading…')).toBeVisible();
  expect(document.title).toBe('Collections – Lorehouse');
});

test('lists the newest version of each collection by language, each opening its main page', async () => {
  library.collections = [
    collectionFixture({ description: 'Tying things', size_bytes: 13_000_000 }),
    collectionFixture({ id: 'old', collection: 'knots_en_all_2026-08', alias: '', latest: false, title: 'Old knots' }),
    collectionFixture({
      id: 'fr',
      collection: 'noeuds_fr_all_2026-09',
      alias: 'noeuds_fr_all',
      title: 'Nœuds',
      language: 'fra',
      flavour: 'maxi',
      article_count: 1,
    }),
  ];
  library.loaded = true;
  const screen = await render(Collections);
  const headings = screen.getByRole('heading', { level: 2 });
  expect(headings.elements().map((h) => h.textContent)).toEqual([english('en'), english('fr')].sort());
  const knots = screen.getByRole('link', { name: 'Knots' });
  await expect.element(knots).toHaveAttribute('href', '/wiki/knots_en_all');
  await expect.element(screen.getByText('Tying things')).toBeVisible();
  await expect.element(screen.getByText('100 articles · 2026-10 · 13.0 MB')).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Nœuds' })).toHaveAttribute('href', '/wiki/noeuds_fr_all');
  await expect.element(screen.getByText('maxi')).toBeVisible();
  await expect.element(screen.getByText('1 article · 2026-09 · 1.0 MB')).toBeVisible();
  expect(screen.getByText('Old knots').elements()).toHaveLength(0);
});

test('an undated collection shows its date', async () => {
  library.collections = [collectionFixture({ collection: 'custom', alias: '', date: '2025-01-02' })];
  library.loaded = true;
  const screen = await render(Collections);
  await expect.element(screen.getByRole('link', { name: 'Knots' })).toHaveAttribute('href', '/wiki/custom');
  await expect.element(screen.getByText('100 articles · 2025-01-02 · 1.0 MB')).toBeVisible();
});

test('says when there are no collections, or why the list failed', async () => {
  library.loaded = true;
  const screen = await render(Collections);
  await expect
    .element(screen.getByText('No collections are installed yet. Admins add packs in Settings.'))
    .toBeVisible();
  library.error = 'down';
  await expect.element(screen.getByRole('alert')).toHaveTextContent('The library couldn’t be loaded: down');
});
