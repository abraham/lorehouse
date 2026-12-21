import { expect, test, type Page } from '@playwright/test';

// The image runs with wikipedia_en_knots_maxi and a fake OIDC provider whose
// sign-in page lists ada (admins) and bob (no groups).
const collection = 'wikipedia_en_knots_maxi';

async function signIn(page: Page, user: 'ada' | 'bob') {
  await page.getByRole('link', { name: 'Sign in', exact: true }).click();
  await page.getByRole('link', { name: `Sign in as ${user}` }).click();
  await expect(page.getByLabel('Account menu')).toBeVisible();
}

test('typeahead suggests titles, with typos, and opens the reader', async ({ page }) => {
  await page.goto('/');
  const box = page.getByRole('combobox', { name: 'Search', exact: true });
  await expect(box).toBeFocused();
  await box.fill('bowlnie');
  await expect(page.getByRole('option').first()).toContainText('Bowline');
  await box.press('ArrowDown');
  await box.press('Enter');
  await expect(page).toHaveURL(`/wiki/${collection}/Bowline`);
  await expect(page.getByRole('heading', { level: 1, name: 'Bowline' })).toBeVisible();
});

test('search results open the reader, with contents and the original view', async ({ page }) => {
  await page.goto(`/search?q=bowline&collection=${collection}`);
  await expect(page.getByRole('heading', { name: 'Results for “bowline”' })).toBeVisible();
  const first = page.locator('.results a').first();
  const title = await first.textContent();
  await first.click();
  await expect(page.getByRole('heading', { level: 1, name: title ?? '' })).toBeVisible();

  await page.goto(`/wiki/${collection}/Bowline`);
  const contents = page.getByRole('complementary', { name: 'Contents' });
  await expect(contents.getByRole('link', { name: 'History' })).toBeVisible();
  // Internal links stay in the app.
  await page.locator('.article-body a[href^="/wiki/"]').first().click();
  await expect(page).toHaveURL(new RegExp(`/wiki/${collection}/`));

  await page.goto(`/wiki/${collection}/Bowline`);
  await page.getByRole('button', { name: 'Original view' }).click();
  const frame = page.locator('iframe.original');
  await expect(frame).toHaveAttribute('sandbox', 'allow-scripts allow-popups');
  await expect(frame).toHaveAttribute('src', `/kiwix/content/${collection}_2026-10/Bowline`);
});

test('anonymous readers are invited to sign in to bookmark', async ({ page }) => {
  await page.goto(`/wiki/${collection}/Bowline`);
  await expect(page.getByRole('link', { name: 'Sign in to bookmark' })).toBeVisible();
  const res = await page.request.get('/me', { maxRedirects: 0 });
  expect(res.status()).toBe(302);
});

test('a user bookmarks an article and finds it in their library; Settings is forbidden', async ({ page }) => {
  await page.goto(`/wiki/${collection}/Bowline`);
  await signIn(page, 'bob');
  await expect(page).toHaveURL(`/wiki/${collection}/Bowline`); // sign-in returns to the article

  const bookmark = page.getByRole('button', { name: '☆ Bookmark' });
  await bookmark.click();
  await expect(page.getByRole('button', { name: '★ Bookmarked' })).toBeVisible();
  await page.getByRole('button', { name: '+ Read later' }).click();
  await expect(page.getByRole('button', { name: '✓ On reading list' })).toBeVisible();

  await page.goto('/me');
  await expect(page.locator('.items').getByRole('link', { name: 'Bowline' })).toBeVisible();
  await page.getByRole('link', { name: 'Reading list' }).click();
  await expect(page.locator('.items').getByRole('link', { name: 'Bowline' })).toBeVisible();
  await page.getByRole('link', { name: 'History' }).click();
  await expect(page.locator('.items').getByRole('link', { name: 'Bowline' })).toBeVisible();

  const settings = await page.goto('/settings');
  expect(settings?.status()).toBe(403);
});

test('an admin manages the library in Settings', async ({ page }) => {
  await page.goto('/');
  await signIn(page, 'ada');
  await page.getByLabel('Account menu').click();
  await page.getByRole('link', { name: 'Settings' }).click();
  await expect(page.getByRole('heading', { name: 'Settings' })).toBeVisible();
  await expect(page.getByText('Live', { exact: true })).toBeVisible(); // the event stream is connected
  await expect(page.getByRole('button', { name: 'Update now' })).toBeVisible();

  // With no packs configured, a run is over in milliseconds; the dashboard
  // still hears of it and shows the run.
  await page.getByRole('button', { name: 'Update now' }).click();
  await expect(page.getByRole('cell', { name: 'manual' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Update now' })).toBeVisible();

  // Library: pin a version; the action shows up in the audit trail.
  await page.getByRole('link', { name: 'Library' }).click();
  const row = page.getByRole('row', { name: /wikipedia_en_knots_maxi_2026-10\.zim/ });
  await expect(row.getByText('ready')).toBeVisible(); // title index
  await row.getByRole('button', { name: 'Pin', exact: true }).click();
  await expect(row.getByText('pinned', { exact: true })).toBeVisible();
  await page.getByRole('link', { name: 'Logs & audit' }).click();
  await expect(page.getByRole('cell', { name: 'version.pin' }).first()).toBeVisible();
  await expect(page.getByRole('region', { name: 'Log lines' })).toContainText('library'); // startup log lines
  await page.getByRole('link', { name: 'Library' }).click();
  await row.getByRole('button', { name: 'Unpin' }).click();
  await expect(row.getByText('pinned', { exact: true })).toHaveCount(0);

  // The MCP switch takes effect at once.
  const mcp = () =>
    page.request.post('/mcp', {
      headers: { Accept: 'application/json, text/event-stream' },
      data: { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'list_collections', arguments: {} } },
    });
  expect((await mcp()).status()).toBe(200);
  await page.getByRole('link', { name: 'MCP', exact: true }).click();
  await page.getByLabel('Enabled').uncheck();
  await page.getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('MCP settings saved.')).toBeVisible();
  expect((await mcp()).status()).toBe(404);
  await page.getByLabel('Enabled').check();
  await page.getByRole('button', { name: 'Save' }).click();
  await expect.poll(async () => (await mcp()).status()).toBe(200);
});

// Holds matching requests back, so a response arrives after the page moved on.
async function delay(page: Page, url: string | RegExp, ms: number) {
  await page.route(url, async (route) => {
    await new Promise((r) => setTimeout(r, ms));
    await route.continue().catch(() => {}); // the page may have cancelled it
  });
}

test("the next article never shows (or deletes) the previous article's bookmark", async ({ page }) => {
  await page.goto(`/wiki/${collection}/Bowline`);
  await signIn(page, 'ada');
  if (await page.getByRole('button', { name: '☆ Bookmark' }).isVisible()) {
    await page.getByRole('button', { name: '☆ Bookmark' }).click();
  }
  await expect(page.getByRole('button', { name: '★ Bookmarked' })).toBeVisible();

  await delay(page, /\/api\/me\/bookmarks\/check/, 8000);
  await page.locator('.article-body a[href$="/Sheet_bend"]').first().click();
  await expect(page.getByRole('heading', { level: 1, name: 'Sheet bend' })).toBeVisible();
  // While the check is pending (well past these timeouts), the buttons start
  // empty rather than showing Bowline's state.
  await expect(page.getByRole('button', { name: '☆ Bookmark' })).toBeVisible({ timeout: 1500 });
  await expect(page.getByRole('button', { name: '★ Bookmarked' })).toHaveCount(0, { timeout: 1500 });
});

test('a slow answer to an earlier search never replaces the current results', async ({ page }) => {
  await delay(page, /\/api\/v1\/search\?.*q=bowline/, 2000);
  await page.goto(`/search?q=bowline&collection=${collection}`);
  const box = page.getByRole('combobox', { name: 'Search', exact: true });
  await box.fill('sheet bend');
  await box.press('Enter');
  await expect(page.getByRole('heading', { name: 'Results for “sheet bend”' })).toBeVisible();
  const first = page.locator('.results a').first();
  await expect(first).toBeVisible();
  const titles = await page.locator('.results a').allTextContents();
  await page.waitForTimeout(2500); // the bowline answer would land now
  expect(await page.locator('.results a').allTextContents()).toEqual(titles);
});

test('hovering prefetches only the link the pointer rests on', async ({ page }) => {
  await page.goto(`/wiki/${collection}/Bowline`);
  const links = page.locator('.article-body a[href^="/wiki/"]');
  await expect(links.first()).toBeVisible();
  const prefetches: string[] = [];
  page.on('request', (req) => {
    if (req.headers()['purpose'] === 'prefetch') prefetches.push(req.url());
  });

  // Sweep across every visible link without stopping, as on the way to something else.
  const viewport = page.viewportSize()!;
  const boxes = [];
  for (const link of await links.all()) {
    const box = await link.boundingBox();
    if (box && box.y > 0 && box.y + box.height < viewport.height) boxes.push(box);
  }
  expect(boxes.length).toBeGreaterThan(5);
  for (const box of boxes) await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  await page.getByRole('heading', { level: 1 }).hover();
  await page.waitForTimeout(300);
  expect(prefetches).toEqual([]);

  // Resting on a link prefetches it, once.
  await links.first().hover();
  await expect.poll(() => prefetches.length).toBe(1);
  await page.waitForTimeout(300);
  expect(prefetches).toHaveLength(1);
});

const serverDefaultCollection = (p: Page) =>
  p.evaluate(async () => {
    const res = await fetch('/api/me/preferences', { cache: 'no-store' });
    return ((await res.json()) as { default_collection: string }).default_collection;
  });

// Preferences sync across devices: a device with nothing stored yet takes the
// default collection from the server, and never writes its own empty one back.
test('a new device keeps the default collection chosen on another', async ({ page, browser }) => {
  await page.goto('/');
  await signIn(page, 'bob');
  await page.getByLabel('Search in').selectOption(collection);
  await expect.poll(() => serverDefaultCollection(page)).toBe(collection);

  // A second browser: empty localStorage, so Home renders before the
  // server's preferences arrive.
  const other = await browser.newContext();
  const second = await other.newPage();
  await second.goto(new URL('/', page.url()).href);
  await signIn(second, 'bob');
  await expect(second.getByLabel('Account menu')).toBeVisible();
  await second.waitForTimeout(500); // room for a stray write to land
  expect(await serverDefaultCollection(second)).toBe(collection);
  await expect(second.getByLabel('Search in')).toHaveValue(collection);

  // The same for the account page, opened directly with nothing stored.
  await second.evaluate(() => localStorage.clear());
  await second.goto(new URL('/me/account', page.url()).href);
  await expect(second.getByLabel('Default collection')).toHaveValue(collection);
  await second.waitForTimeout(500);
  expect(await serverDefaultCollection(second)).toBe(collection);

  await second.goto(new URL('/', page.url()).href);
  await second.getByLabel('Search in').selectOption('');
  await expect.poll(() => serverDefaultCollection(second)).toBe('');
  await other.close();
});

// A page in a lazy chunk that fails to load (an update replaced the chunk under
// an open tab, or the connection dropped) says so and offers a reload.
test('a page whose chunk fails to load offers a reload', async ({ page }) => {
  await page.goto('/');
  await signIn(page, 'bob');
  await page.route('**/assets/MyLibrary-*.js', (r) => r.abort());
  await page.goto('/me');
  await expect(page.getByRole('alert')).toContainText('This page didn’t load');

  await page.unroute('**/assets/MyLibrary-*.js');
  await page.getByRole('button', { name: 'Reload' }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'My library' })).toBeVisible();
});

test("the reader's title, contents and display menu follow the page", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.goto(`/wiki/${collection}/Bowline`);
  await expect(page).toHaveTitle('Bowline – Lorehouse');
  const history = page.getByRole('complementary', { name: 'Contents' }).getByRole('link', { name: 'History' });
  await expect(history).toBeVisible();
  // The contents collapse when the window narrows, and open when it widens.
  await page.setViewportSize({ width: 800, height: 800 });
  await expect(history).toBeHidden();
  await page.setViewportSize({ width: 1280, height: 800 });
  await expect(history).toBeVisible();

  await page.getByLabel('Display settings').click();
  await page.getByLabel('Theme').selectOption('dark');
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');

  await page.goto(`/wiki/${collection}/No_such_article`);
  await expect(page.getByRole('heading', { name: 'Article not found' })).toBeVisible();
  await expect(page).toHaveTitle('Article not found – Lorehouse');
});

test('suggestions, results and menus work from the keyboard', async ({ page }) => {
  // Suggestions are options, not links; clicking one opens it.
  await page.goto('/');
  await page.getByRole('combobox', { name: 'Search', exact: true }).fill('bowlnie');
  await expect(page.getByRole('option').first()).toContainText('Bowline');
  await expect(page.getByRole('listbox').getByRole('link')).toHaveCount(0);
  await page.getByRole('option').first().click();
  await expect(page).toHaveURL(`/wiki/${collection}/Bowline`);

  // The arrow keys scroll the results page until a result has focus.
  await page.goto(`/search?q=bowline&collection=${collection}`);
  const results = page.locator('.results a');
  await expect(results.nth(1)).toBeVisible();
  await page.keyboard.press('ArrowDown');
  await expect(results.first()).not.toBeFocused();
  await results.first().focus();
  await page.keyboard.press('ArrowDown');
  await expect(results.nth(1)).toBeFocused();
  await page.keyboard.press('ArrowUp');
  await expect(results.first()).toBeFocused();

  // Menus close on Escape (focus returns to the button) and on a click outside.
  await signIn(page, 'bob');
  const account = page.getByLabel('Account menu');
  await expect(account).toHaveAccessibleName(/^bob/i);
  await account.click();
  const bookmarks = page.getByRole('link', { name: 'Bookmarks' });
  await expect(bookmarks).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(bookmarks).toBeHidden();
  await expect(account).toBeFocused();
  await account.click();
  await expect(bookmarks).toBeVisible();
  await page.mouse.click(5, 500);
  await expect(bookmarks).toBeHidden();
});

test('language names, themes and failed requests show', async ({ page }) => {
  // Collections are grouped by language name, from the ZIM's ISO 639-3 code.
  await page.goto('/');
  await expect(page.getByLabel('Search in').locator('optgroup[label="English"]')).toHaveCount(1);

  // The theme follows the system unless the reader picks one.
  const background = () => page.evaluate(() => getComputedStyle(document.documentElement).backgroundColor);
  await page.emulateMedia({ colorScheme: 'dark' });
  await expect.poll(background).toBe('rgb(22, 27, 31)');
  await page.goto(`/wiki/${collection}/Bowline`);
  await page.getByLabel('Display settings').click();
  await page.getByLabel('Theme').selectOption('light');
  await expect.poll(background).toBe('rgb(246, 241, 231)');
  await page.emulateMedia({ colorScheme: 'light' });
  await page.getByLabel('Theme').selectOption('dark');
  await expect.poll(background).toBe('rgb(22, 27, 31)');
  await page.getByLabel('Theme').selectOption('system');
  await expect.poll(background).toBe('rgb(246, 241, 231)');

  // A failed bookmark check or preferences sync says so instead of looking fine.
  await signIn(page, 'bob');
  await page.route('**/api/me/bookmarks/check?*', (r) => r.fulfill({ status: 500, json: { error: 'boom' } }));
  await page.goto(`/wiki/${collection}/Sheet_bend`);
  await expect(page.getByRole('alert')).toContainText('Couldn’t check this article’s bookmarks');

  await page.route('**/api/me/preferences', (r) =>
    r.request().method() === 'PUT' ? r.fulfill({ status: 500, json: { error: 'boom' } }) : r.continue(),
  );
  await page.goto('/me/account');
  await page.getByLabel('Page width').selectOption('wide');
  await expect(page.getByRole('alert')).toContainText('syncing failed');
});

// The clean view lays out MediaWiki's figures, galleries and formulas itself:
// the sanitizer keeps their classes but not MediaWiki's stylesheets.
test('the clean view keeps the wiki layout', async ({ page }) => {
  const style = (selector: string, property: string) =>
    page
      .locator(`.article-body ${selector}`)
      .first()
      .evaluate((e, p) => getComputedStyle(e).getPropertyValue(p), property);
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.emulateMedia({ colorScheme: 'dark' });

  await page.goto(`/wiki/${collection}/Knot`);
  await expect.poll(() => style('figure.mw-halign-right', 'float')).toBe('right');
  expect(await style('figure.mw-halign-right > figcaption', 'display')).toBe('table-caption');

  await page.goto(`/wiki/${collection}/Handcuff_knot`);
  await expect.poll(() => style('ul.gallery', 'display')).toBe('flex');

  await page.goto(`/wiki/${collection}/Virtual_knot`);
  await expect.poll(() => style('.mwe-math-mathml-a11y', 'width')).toBe('1px');
  expect(await style('.mwe-math-fallback-image-inline', 'filter')).toBe('invert(1) hue-rotate(180deg)');

  // Too narrow to float: figures go between paragraphs.
  await page.setViewportSize({ width: 390, height: 800 });
  await page.goto(`/wiki/${collection}/Knot`);
  await expect.poll(() => style('figure.mw-halign-right', 'float')).toBe('none');
});

test('the Collections page lists the library and opens a collection’s main page', async ({ page }) => {
  await page.goto('/');
  await page.getByRole('link', { name: 'Collections', exact: true }).click();
  await expect(page).toHaveURL('/collections');
  await page.reload(); // the server serves the app here too
  await page.getByRole('link', { name: 'Knots by Wikipedia' }).click();
  await expect(page).toHaveURL(`/wiki/${collection}`);
  // The main page's article cards: masonry columns, titles over the pictures.
  const card = page.locator('.article-body a.item').first();
  await expect(card).toBeVisible();
  expect(await card.evaluate((a) => getComputedStyle(a.parentElement!).columnWidth)).not.toBe('auto');
  expect(await card.locator('figcaption').evaluate((f) => getComputedStyle(f).position)).toBe('absolute');
});

test('the header is the same height with or without its search box', async ({ page }) => {
  const height = () => page.locator('header').evaluate((h) => h.getBoundingClientRect().height);
  await page.goto('/');
  await expect(page.getByRole('combobox', { name: 'Search', exact: true })).toBeVisible();
  const home = await height(); // the page's own search box; none in the header
  await page.goto('/collections');
  await expect(page.locator('header').getByRole('combobox', { name: 'Search' })).toBeVisible();
  expect(await height()).toBe(home);
});
