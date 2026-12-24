import { expect, test } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { library } from '../lib/packs.svelte';
import { packFixture } from '../test/fixtures';
import Packs from './Packs.svelte';

const english = (name: string) => new Intl.DisplayNames(undefined, { type: 'language' }).of(name);

test('waits for the library', async () => {
  const screen = await render(Packs);
  await expect.element(screen.getByText('Loading…')).toBeVisible();
  expect(document.title).toBe('Library – Lorehouse');
});

test('lists the packs by language, each opening its main page', async () => {
  library.set([
    packFixture({ description: 'Tying things', size_bytes: 13_000_000 }),
    packFixture({
      id: 'fr',
      pack: 'noeuds_fr_all',
      version: 'noeuds_fr_all_2026-09',
      title: 'Nœuds',
      language: 'fra',
      flavour: 'maxi',
      article_count: 1,
    }),
  ]);
  const screen = await render(Packs);
  const headings = screen.getByRole('heading', { level: 2 });
  expect(headings.elements().map((h) => h.textContent)).toEqual([english('en'), english('fr')].sort());
  const knots = screen.getByRole('link', { name: 'Knots' });
  await expect.element(knots).toHaveAttribute('href', '/wiki/knots_en_all');
  await expect.element(screen.getByText('Tying things')).toBeVisible();
  await expect.element(screen.getByText('100 articles · 2026-10 · 13.0 MB')).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Nœuds' })).toHaveAttribute('href', '/wiki/noeuds_fr_all');
  await expect.element(screen.getByText('maxi')).toBeVisible();
  await expect.element(screen.getByText('1 article · 2026-09 · 1.0 MB')).toBeVisible();
});

test('an undated pack shows its date', async () => {
  library.set([packFixture({ pack: 'custom', version: 'custom', date: '2025-01-02' })]);
  const screen = await render(Packs);
  await expect.element(screen.getByRole('link', { name: 'Knots' })).toHaveAttribute('href', '/wiki/custom');
  await expect.element(screen.getByText('100 articles · 2025-01-02 · 1.0 MB')).toBeVisible();
});

test('says when there are no packs, or why the list failed', async () => {
  library.set([]);
  const screen = await render(Packs);
  await expect.element(screen.getByText('No packs are installed yet. Admins add packs in Settings.')).toBeVisible();
  library.fail(new Error('down'));
  await expect.element(screen.getByRole('alert')).toHaveTextContent('Couldn’t load the library: down Try again');
});
