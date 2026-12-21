import { expect, test } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { library } from '../lib/collections.svelte';
import { collectionFixture } from '../test/fixtures';
import CollectionPicker from './CollectionPicker.svelte';

function setup(props: { label?: string; all?: string } = {}) {
  library.collections = [
    collectionFixture(),
    collectionFixture({ collection: 'knots_en_all_2025-10', latest: false, title: 'Old knots' }),
    collectionFixture({ collection: 'ropes_fr_2026-10', alias: '', title: 'Cordes', language: 'fra', flavour: 'maxi' }),
  ];
  library.loaded = true;
  let value = '';
  const screen = render(CollectionPicker, {
    ...props,
    get value() {
      return value;
    },
    set value(v: string) {
      value = v;
    },
  });
  return { screen, value: () => value };
}

test('lists the current collections by language and binds the pick', async () => {
  const { screen, value } = setup();
  const select = (await screen).getByRole('combobox', { name: 'Collection' });
  const groups = [...select.element().querySelectorAll('optgroup')].map((g) => [
    g.label,
    [...g.querySelectorAll('option')].map((o) => [o.value, o.textContent]),
  ]);
  expect(groups).toEqual([
    ['English', [['knots_en_all', 'Knots']]],
    ['French', [['ropes_fr_2026-10', 'Cordes (maxi)']]],
  ]);
  await select.selectOptions('ropes_fr_2026-10');
  expect(value()).toBe('ropes_fr_2026-10');
});

test('an "all" option and a custom label', async () => {
  const { screen, value } = setup({ label: 'Search in', all: 'All collections' });
  const select = (await screen).getByRole('combobox', { name: 'Search in' });
  await expect.element(select).toHaveValue('');
  await select.selectOptions('knots_en_all');
  expect(value()).toBe('knots_en_all');
  await select.selectOptions('All collections');
  expect(value()).toBe('');
});

// In a row of controls (Home: the picker beside "Random article"), the select
// fills the row's height, as a button beside it does.
test('the select fills the height of its row', async () => {
  const screen = await setup().screen;
  Object.assign(screen.container.style, { display: 'flex', height: '60px' });
  const select = screen.getByRole('combobox', { name: 'Collection' }).element();
  expect(select.getBoundingClientRect().height).toBe(60);
});
