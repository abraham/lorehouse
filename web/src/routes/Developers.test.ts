import { expect, test } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { library } from '../lib/collections.svelte';
import { collectionFixture } from '../test/fixtures';
import Developers from './Developers.svelte';

const codes = (screen: Awaited<ReturnType<typeof render>>) =>
  Array.from(screen.container.querySelectorAll('pre'), (p) => p.textContent ?? '');

test('describes the MCP server and the REST API at this server’s address', async () => {
  const screen = await render(Developers);
  await expect.element(screen.getByRole('heading', { name: 'MCP server' })).toBeVisible();
  await expect.element(screen.getByRole('heading', { name: 'REST API' })).toBeVisible();
  const blocks = codes(screen);
  expect(blocks[0]).toBe(`${location.origin}/mcp`);
  expect(JSON.parse(blocks[1])).toEqual({ servers: { lorehouse: { type: 'http', url: `${location.origin}/mcp` } } });
  expect(JSON.parse(blocks[2])).toEqual({ mcpServers: { lorehouse: { url: `${location.origin}/mcp` } } });
  expect(blocks[3]).toBe(`claude mcp add --transport http lorehouse ${location.origin}/mcp`);
  expect(JSON.parse(blocks[4]).mcpServers.lorehouse.args).toEqual(['-y', 'mcp-remote', `${location.origin}/mcp`]);
  for (const tool of [
    'list_collections',
    'suggest_titles',
    'search',
    'get_summary',
    'get_sections',
    'get_article',
    'random_article',
  ]) {
    await expect.element(screen.getByRole('cell', { name: tool, exact: true })).toBeVisible();
  }
  await expect
    .element(screen.getByRole('link', { name: '/api/v1/openapi.json' }))
    .toHaveAttribute('href', '/api/v1/openapi.json');
  await expect
    .element(screen.getByRole('link', { name: 'the MCP guide' }))
    .toHaveAttribute('href', 'https://github.com/abraham/lorehouse/blob/main/docs/mcp.md');
});

test('examples use an installed collection, or a sample name before the library loads', async () => {
  const screen = await render(Developers);
  expect(codes(screen).at(-1)).toContain('collection=wikipedia_en_all_maxi');
  library.collections = [collectionFixture()];
  library.loaded = true;
  await expect
    .poll(() => codes(screen).at(-1))
    .toBe(
      `curl '${location.origin}/api/v1/search?q=history&collection=knots_en_all'\n` +
        `curl '${location.origin}/api/v1/article/knots_en_all/?format=markdown'`,
    );
});
