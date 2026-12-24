import { expect, test, type Page } from '@playwright/test';

// Every page renders without a CSP violation or an uncaught error: the
// SPA's policy is strict (no inline scripts or styles), so anything that
// needs loosening shows up here first.
const pack = 'wikipedia_en_knots_maxi';

function watch(page: Page): string[] {
  const problems: string[] = [];
  page.on('pageerror', (err) => problems.push(`${page.url()}: ${err.message}`));
  page.on('console', (msg) => {
    if (msg.type() === 'error' && /Content.Security.Policy|Refused to/i.test(msg.text()))
      problems.push(`${page.url()}: ${msg.text()}`);
  });
  return problems;
}

async function visit(page: Page, paths: string[], ready: (path: string) => Promise<void> = async () => {}) {
  for (const path of paths) {
    await page.goto(path);
    await ready(path);
    await page.waitForLoadState('networkidle');
  }
}

test('public pages', async ({ page }) => {
  const problems = watch(page);
  await visit(page, [
    '/',
    `/search?q=bowline&pack=${pack}`,
    `/wiki/${pack}/Bowline`,
    '/packs',
    '/developers',
    '/nowhere',
  ]);
  await page.goto(`/wiki/${pack}/Bowline`);
  await page.getByRole('button', { name: 'Original view' }).click();
  await page.getByLabel('Display settings').click();
  await page.getByRole('button', { name: 'Larger text' }).click();
  await page.waitForLoadState('networkidle');
  expect(problems).toEqual([]);
});

test('signed-in and admin pages', async ({ page }) => {
  const problems = watch(page);
  await page.goto('/');
  await page.getByRole('link', { name: 'Sign in', exact: true }).click();
  await page.getByRole('link', { name: 'Sign in as ada' }).click();
  await expect(page.getByLabel('Account menu')).toBeVisible();
  await visit(page, ['/me', '/me/reading', '/me/history', '/me/account']);
  const tabs = ['', '/library', '/library/add', '/schedule', '/notifications', '/users', '/mcp', '/logs'];
  // The event stream never settles the network; wait for each page's heading instead.
  for (const tab of tabs) {
    await page.goto('/settings' + tab);
    await expect(page.getByRole('heading', { name: 'Settings' })).toBeVisible();
    await page.waitForTimeout(300);
  }
  expect(problems).toEqual([]);
});
