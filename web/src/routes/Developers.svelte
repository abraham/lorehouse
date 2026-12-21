<script lang="ts">
  // For people connecting programs to this Lorehouse: the MCP server for AI
  // assistants and the REST API, with this server's own address and one of
  // its collections in every example.
  import { collectionName, currentCollections, library } from '../lib/collections.svelte';

  const origin = location.origin;
  const docs = 'https://github.com/abraham/lorehouse/blob/main/docs';
  const example = $derived(
    library.loaded && currentCollections().length ? collectionName(currentCollections()[0]) : 'wikipedia_en_all_maxi',
  );

  const tools = [
    ['list_collections', '', 'Installed collections and versions'],
    ['suggest_titles', 'prefix, collection?, limit?', 'Articles whose title starts with prefix; tolerates typos'],
    ['search', 'query, collection?, limit?', 'Full-text matches with snippets'],
    ['get_summary', 'collection, path', 'The introduction as plain text'],
    ['get_sections', 'collection, path', 'The table of contents, with section ids'],
    ['get_article', 'collection, path, section?, max_chars?, offset?', 'Markdown, a page at a time'],
    ['random_article', 'collection?', 'A random article'],
  ];

  const endpoints = [
    ['GET /collections', 'Every installed version: name, alias, title, language, date, counts, size.'],
    ['GET /suggest?q=&collection=&limit=', 'Titles starting with q, tolerating typos. Up to 20.'],
    ['GET /search?q=&collection=&lang=&start=&count=', 'Full-text search with snippets. Up to 50 per page.'],
    [
      'GET /article/{collection}/{path}?format=json|markdown|html&section=',
      'A cleaned article: title, lead, contents, sanitized HTML, source and license. An empty path is the main page.',
    ],
    ['GET /random?collection=', 'A random article.'],
  ];

  const vscode = $derived(JSON.stringify({ servers: { lorehouse: { type: 'http', url: `${origin}/mcp` } } }, null, 2));
  const cursor = $derived(JSON.stringify({ mcpServers: { lorehouse: { url: `${origin}/mcp` } } }, null, 2));
  const claudeDesktop = $derived(
    JSON.stringify(
      { mcpServers: { lorehouse: { command: 'npx', args: ['-y', 'mcp-remote', `${origin}/mcp`] } } },
      null,
      2,
    ),
  );
</script>

<svelte:head><title>API – Lorehouse</title></svelte:head>

<div class="page">
  <h1>API</h1>
  <p class="lead">
    Programs can read this library too: AI assistants through the MCP server, and scripts through the REST API. Both are
    read-only and need no account.
  </p>

  <section aria-labelledby="mcp">
    <h2 id="mcp">MCP server</h2>
    <p>
      Lorehouse is a <a href="https://modelcontextprotocol.io" rel="noreferrer">Model Context Protocol</a> server, so AI assistants
      and agents can search and read the library. It can’t see anyone’s bookmarks or history.
    </p>
    <pre><code>{origin}/mcp</code></pre>
    <p class="muted">Streamable HTTP, without sessions. Admins can turn it off in Settings; it then answers 404.</p>

    <h3>Tools</h3>
    <div class="table">
      <table>
        <thead><tr><th>Tool</th><th>Arguments</th><th>Returns</th></tr></thead>
        <tbody>
          {#each tools as [name, args, returns] (name)}
            <tr><td><code>{name}</code></td><td><code>{args}</code></td><td>{returns}</td></tr>
          {/each}
        </tbody>
      </table>
    </div>
    <p>
      Every article comes with its Lorehouse <code>url</code>, the original <code>source_url</code> and its license;
      Wikipedia text is CC BY-SA, so keep the attribution when you quote it. The resource template
      <code>lorehouse://{'{collection}'}/{'{+path}'}</code> returns a whole article as Markdown.
    </p>

    <h3>Connect a client</h3>
    <p>
      <strong>VS Code</strong> (GitHub Copilot), in <code>.vscode/mcp.json</code> or your user <code>mcp.json</code>:
    </p>
    <pre><code>{vscode}</code></pre>
    <p><strong>Cursor</strong>, in <code>~/.cursor/mcp.json</code>:</p>
    <pre><code>{cursor}</code></pre>
    <p><strong>Claude Code</strong>:</p>
    <pre><code>claude mcp add --transport http lorehouse {origin}/mcp</code></pre>
    <p>
      <strong>Claude Desktop</strong> connects from Anthropic’s cloud, which can’t reach a home network, so it runs the
      <code>mcp-remote</code> bridge on your computer (needs Node.js), in <code>claude_desktop_config.json</code>:
    </p>
    <pre><code>{claudeDesktop}</code></pre>
  </section>

  <section aria-labelledby="rest">
    <h2 id="rest">REST API</h2>
    <p>
      JSON at <code>{origin}/api/v1</code>, open to every origin. The machine-readable spec is
      <a href="/api/v1/openapi.json">/api/v1/openapi.json</a> (OpenAPI 3.1).
    </p>

    <h3>Naming collections</h3>
    <p>
      Use a collection’s alias, such as <code>{example}</code>, for its newest version; links in responses keep it, so
      they follow updates. A dated name (the alias with <code>_YYYY-MM</code>) is one version, and its answers never
      change. <code>/collections</code> lists both.
    </p>

    <h3>Endpoints</h3>
    <div class="table">
      <table>
        <thead><tr><th>Endpoint</th><th>Returns</th></tr></thead>
        <tbody>
          {#each endpoints as [endpoint, returns] (endpoint)}
            <tr><td><code>{endpoint}</code></td><td>{returns}</td></tr>
          {/each}
        </tbody>
      </table>
    </div>

    <h3>Examples</h3>
    <pre><code
        >curl '{origin}/api/v1/search?q=history&collection={example}'
curl '{origin}/api/v1/article/{example}/?format=markdown'</code
      ></pre>

    <h3>Errors and limits</h3>
    <p>
      Errors are JSON, <code>{'{"error": "…"}'}</code>, with a 4xx or 5xx status. Requests are limited per client
      address; over the limit the answer is 429 with <code>Retry-After</code>. A 503 means the content server is still
      starting.
    </p>
  </section>

  <p class="more">
    More detail: <a href="{docs}/api.md" rel="noreferrer">the API guide</a> and
    <a href="{docs}/mcp.md" rel="noreferrer">the MCP guide</a>.
  </p>
</div>

<style>
  .page {
    max-width: 46rem;
    margin: 2rem auto;
    padding: 0 1.25rem;
  }

  h1 {
    font-size: 1.5rem;
    margin: 0 0 0.5rem;
  }

  h2 {
    margin: 2rem 0 0.5rem;
    padding-bottom: 0.2rem;
    border-bottom: 1px solid var(--border);
    font-size: 1.25rem;
  }

  h3 {
    margin: 1.5rem 0 0.4rem;
    font-size: 1rem;
  }

  .lead {
    color: var(--muted);
  }

  /* Named fonts: a bare "monospace" makes browsers shrink the text further. */
  pre,
  code {
    font-family: ui-monospace, 'SF Mono', Menlo, Consolas, 'Liberation Mono', monospace;
  }

  pre {
    overflow-x: auto;
    padding: 0.7rem 0.9rem;
    border: 1px solid var(--border);
    border-radius: 0.5rem;
    background: var(--card);
    font-size: 0.95rem;
  }

  code {
    font-size: 0.875em;
  }

  pre code {
    font-size: inherit;
  }

  .table {
    overflow-x: auto;
  }

  table {
    border-collapse: collapse;
    width: 100%;
    font-size: 0.9rem;
  }

  th,
  td {
    padding: 0.35rem 0.5rem;
    border-bottom: 1px solid var(--border);
    text-align: left;
    vertical-align: top;
  }

  .more {
    margin-top: 2rem;
    color: var(--muted);
  }
</style>
