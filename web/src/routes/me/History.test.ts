import { expect, test, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { formatTime } from '../../lib/api';
import { session } from '../../lib/session.svelte';
import type { HistoryEntry, Me } from '../../lib/types';
import { json, mockFetch, pending } from '../../test/fetch';
import { historyFixture, meFixture } from '../../test/fixtures';
import History from './History.svelte';

const first = 'GET /api/me/history?limit=100';

/** Noon, local time, some days ago. */
function noon(daysAgo: number): number {
  const d = new Date();
  d.setDate(d.getDate() - daysAgo);
  d.setHours(12, 0, 0, 0);
  return d.getTime() / 1000;
}

const entry = (id: number, viewed_at: number, title = `Knot ${id}`): HistoryEntry =>
  historyFixture({ id, viewed_at, title, url: `/wiki/knots_en_all/Knot_${id}` });

const older = new Date(2026, 9, 5, 9, 30).getTime() / 1000;
const olderLabel = new Date(2026, 9, 5).toLocaleDateString(undefined, {
  weekday: 'long',
  year: 'numeric',
  month: 'long',
  day: 'numeric',
});

async function setup(routes: Record<string, unknown>, me: Me | null = meFixture()) {
  session.set(me);
  const f = mockFetch(routes);
  const screen = await render(History);
  return { f, screen };
}

const day = (screen: Awaited<ReturnType<typeof setup>>['screen'], label: string) =>
  [...screen.container.querySelectorAll('section')].find((s) => s.querySelector('h2')?.textContent?.includes(label));

test('groups history by day, newest first', async () => {
  const entries = [entry(1, noon(0) + 60, 'Bowline'), entry(2, noon(0)), entry(3, noon(1)), entry(4, older)];
  const { screen, f } = await setup({ [first]: { history: entries, paused: false } });
  await expect.element(screen.getByRole('heading', { name: /Today/ })).toBeVisible();
  const headings = [...screen.container.querySelectorAll('h2')].map((h) => h.firstChild?.textContent?.trim());
  expect(headings).toEqual(['Today', 'Yesterday', olderLabel]);
  expect([...day(screen, 'Today')!.querySelectorAll('li a')].map((a) => a.textContent)).toEqual(['Bowline', 'Knot 2']);
  await expect
    .element(screen.getByRole('link', { name: 'Knot 4' }))
    .toHaveAttribute('href', '/wiki/knots_en_all/Knot_4');
  await expect.element(screen.getByText(formatTime(older))).toBeVisible();
  await expect.element(screen.getByRole('button', { name: 'Pause history' })).toHaveAttribute('aria-pressed', 'false');
  await expect.element(screen.getByRole('button', { name: 'Clear all' })).toBeVisible();
  await expect.element(screen.getByRole('button', { name: 'Older' })).not.toBeInTheDocument();
  await expect.element(screen.getByText(/History is paused/)).not.toBeInTheDocument();
  expect(f.calls[0].headers).toEqual({});
});

test('says when there is no history, only once loaded', async () => {
  let answer: (v: unknown) => void = () => {};
  const { screen } = await setup({ [first]: () => new Promise((r) => (answer = r)) });
  await expect.element(screen.getByRole('button', { name: 'Pause history' })).toBeVisible();
  await expect.element(screen.getByText('No history.')).not.toBeInTheDocument();
  answer({ history: [], paused: false });
  await expect.element(screen.getByText('No history.')).toBeVisible();
  await expect.element(screen.getByRole('button', { name: 'Clear all' })).not.toBeInTheDocument();
});

test('the filter hides entries and days that don’t match', async () => {
  const entries = [entry(1, noon(0), 'Bowline'), entry(2, noon(0), 'Sheet bend'), entry(3, noon(1), 'Clove hitch')];
  const { screen } = await setup({ [first]: { history: entries, paused: false } });
  await screen.getByRole('searchbox', { name: 'Filter history' }).fill('  BOW ');
  await expect.element(screen.getByRole('link', { name: 'Sheet bend' })).not.toBeInTheDocument();
  await expect.element(screen.getByRole('link', { name: 'Bowline' })).toBeVisible();
  await expect.element(screen.getByRole('heading', { name: /Yesterday/ })).not.toBeInTheDocument();
  await screen.getByRole('searchbox', { name: 'Filter history' }).fill('');
  await expect.element(screen.getByRole('link', { name: 'Clove hitch' })).toBeVisible();
});

test('Older loads the page after the last entry', async () => {
  const page1 = Array.from({ length: 100 }, (_, i) => entry(200 - i, noon(1) - i));
  const last = page1[99];
  const { screen, f } = await setup({
    [first]: { history: page1, paused: false },
    [`GET /api/me/history?limit=100&before=${last.viewed_at}&before_id=${last.id}`]: {
      history: [entry(1, older)],
      paused: false,
    },
  });
  await screen.getByRole('button', { name: 'Older' }).click();
  await expect.element(screen.getByRole('link', { name: 'Knot 1', exact: true })).toBeVisible();
  await expect.element(screen.getByRole('link', { name: 'Knot 200' })).toBeVisible();
  await expect.element(screen.getByRole('button', { name: 'Older' })).not.toBeInTheDocument();
  expect(f.calls[1].url).toBe(`/api/me/history?limit=100&before=${last.viewed_at}&before_id=101`);
});

test('a second click on Older while a page loads asks for it once', async () => {
  const page1 = Array.from({ length: 100 }, (_, i) => entry(200 - i, noon(1) - i));
  const last = page1[99];
  let finish!: (body: unknown) => void;
  const { screen, f } = await setup({
    [first]: { history: page1, paused: false },
    [`GET /api/me/history?limit=100&before=${last.viewed_at}&before_id=${last.id}`]: () =>
      new Promise((resolve) => (finish = resolve)),
  });
  const olderButton = screen.getByRole('button', { name: 'Older' });
  await expect.element(olderButton).toBeVisible();
  const button = olderButton.element() as HTMLButtonElement;
  button.click();
  button.click();
  await expect.element(olderButton).toBeDisabled();
  finish({ history: [entry(1, older)], paused: false });
  await expect.element(screen.getByRole('link', { name: 'Knot 1', exact: true })).toBeVisible();
  expect(screen.getByRole('link', { name: 'Knot 1', exact: true }).elements()).toHaveLength(1);
  expect(f.calls).toHaveLength(2);
});

test('a failed load says why, not that there’s no history, and tries again', async () => {
  const { screen } = await setup({ [first]: json({ error: 'database busy' }, 503) });
  await expect
    .element(screen.getByRole('alert'))
    .toHaveTextContent('Couldn’t load your history: database busy Try again');
  await expect.element(screen.getByText('No history.')).not.toBeInTheDocument();
  await expect.element(screen.getByRole('button', { name: 'Pause history' })).toBeDisabled();
  mockFetch({ [first]: { history: [entry(1, noon(0))], paused: false } });
  await screen.getByRole('button', { name: 'Try again' }).click();
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).toBeVisible();
  await expect.element(screen.getByRole('alert')).not.toBeInTheDocument();
});

test('a network failure on load says why', async () => {
  const { screen } = await setup({ [first]: () => Promise.reject('offline') });
  await expect.element(screen.getByRole('alert')).toHaveTextContent('Couldn’t load your history: offline Try again');
});

test('shows when history is paused, and resumes it', async () => {
  const me = meFixture({ history_paused: true });
  const { screen, f } = await setup(
    { [first]: { history: [], paused: true }, 'PUT /api/me/history/paused': { paused: false } },
    me,
  );
  await expect.element(screen.getByText('History is paused: articles you read aren’t recorded.')).toBeVisible();
  const toggle = screen.getByRole('button', { name: 'Resume history' });
  await expect.element(toggle).toHaveAttribute('aria-pressed', 'true');
  await toggle.click();
  await expect.element(screen.getByRole('button', { name: 'Pause history' })).toBeVisible();
  await expect.element(screen.getByText(/History is paused/)).not.toBeInTheDocument();
  expect(f.to('PUT', '/api/me/history/paused')[0].body).toEqual({ paused: false });
  expect(session.data?.history_paused).toBe(false);
});

test('pausing works without a session to update', async () => {
  const { screen, f } = await setup(
    { [first]: { history: [], paused: false }, 'PUT /api/me/history/paused': { paused: true } },
    null,
  );
  await screen.getByRole('button', { name: 'Pause history' }).click();
  await expect.element(screen.getByText(/History is paused/)).toBeVisible();
  expect(f.to('PUT', '/api/me/history/paused')[0].body).toEqual({ paused: true });
  expect(session.data).toBeNull();
});

test('deletes one entry', async () => {
  const { screen, f } = await setup({
    [first]: { history: [entry(1, noon(0)), entry(2, noon(0))], paused: false },
    'DELETE /api/me/history/1': json(null, 204),
  });
  await screen.getByRole('button', { name: 'Delete Knot 1 from history' }).click();
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).not.toBeInTheDocument();
  await expect.element(screen.getByRole('link', { name: 'Knot 2' })).toBeVisible();
  expect(f.to('DELETE', '/api/me/history/1')[0].headers['x-csrf-token']).toBe('csrf-1');
});

test('deletes one day', async () => {
  const today = new Date();
  today.setHours(0, 0, 0, 0);
  const start = today.getTime() / 1000;
  const tomorrow = new Date(today);
  tomorrow.setDate(tomorrow.getDate() + 1);
  const end = tomorrow.getTime() / 1000;
  const { screen, f } = await setup({
    [first]: { history: [entry(1, noon(0)), entry(2, start), entry(3, noon(1))], paused: false },
    'DELETE /api/me/history': json(null, 204),
  });
  await expect.element(screen.getByRole('link', { name: 'Knot 2' })).toBeVisible();
  await screen.getByRole('button', { name: 'Delete day' }).first().click();
  await expect.element(screen.getByRole('heading', { name: /Today/ })).not.toBeInTheDocument();
  await expect.element(screen.getByRole('link', { name: 'Knot 3' })).toBeVisible();
  expect(f.calls[1].url).toBe(`/api/me/history?from=${start}&to=${end}`);
});

test('Clear all asks first', async () => {
  vi.stubGlobal('confirm', () => false);
  const { screen, f } = await setup({ [first]: { history: [entry(1, noon(0))], paused: false } });
  await screen.getByRole('button', { name: 'Clear all' }).click();
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).toBeVisible();
  expect(f.calls).toHaveLength(1);
});

test('Clear all deletes everything', async () => {
  vi.stubGlobal('confirm', () => true);
  const page1 = Array.from({ length: 100 }, (_, i) => entry(i + 1, noon(0) - i));
  const { screen, f } = await setup({
    [first]: { history: page1, paused: false },
    'DELETE /api/me/history': json(null, 204),
  });
  await expect.element(screen.getByRole('button', { name: 'Older' })).toBeVisible();
  await screen.getByRole('button', { name: 'Clear all' }).click();
  await expect.element(screen.getByText('No history.')).toBeVisible();
  await expect.element(screen.getByRole('button', { name: 'Older' })).not.toBeInTheDocument();
  expect(f.to('DELETE', '/api/me/history')[0].url).toBe('/api/me/history');
});

test('a failed action says why, and clears on the next one', async () => {
  const { screen } = await setup({
    [first]: { history: [entry(1, noon(0)), entry(2, noon(0))], paused: false },
    'DELETE /api/me/history/1': json({ error: 'locked' }, 409),
    'DELETE /api/me/history/2': () => Promise.reject('offline'),
    'PUT /api/me/history/paused': { paused: true },
  });
  await screen.getByRole('button', { name: 'Delete Knot 1 from history' }).click();
  await expect.element(screen.getByRole('alert')).toHaveTextContent('locked');
  await expect.element(screen.getByRole('link', { name: 'Knot 1' })).toBeVisible();
  await screen.getByRole('button', { name: 'Delete Knot 2 from history' }).click();
  await expect.element(screen.getByRole('alert')).toHaveTextContent('offline');
  await screen.getByRole('button', { name: 'Pause history' }).click();
  await expect.element(screen.getByRole('alert')).not.toBeInTheDocument();
});

test('shows Loading… before the first answer', async () => {
  const { screen } = await setup({ [first]: pending });
  await expect.element(screen.getByRole('button', { name: 'Pause history' })).toBeVisible();
  await expect.element(screen.getByText('Loading…')).toBeVisible();
  expect(screen.container.querySelectorAll('section')).toHaveLength(0);
  await expect.element(screen.getByText('No history.')).not.toBeInTheDocument();
});
