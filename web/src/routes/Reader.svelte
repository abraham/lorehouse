<script lang="ts">
  import { ApiError, content, escapePath, parseWikiPath, request, wikiURL } from '../lib/api';
  import { bookName, findBook, library, packName, versionDate, versionsOf } from '../lib/books.svelte';
  import { prefs, savePrefs } from '../lib/prefs.svelte';
  import { loginURL, route } from '../lib/router.svelte';
  import { send, session } from '../lib/session.svelte';
  import type { Article, Bookmark } from '../lib/types';

  const target = $derived(parseWikiPath(route.path));
  let article = $state<Article | null>(null);
  let error = $state<{ status: number; message: string } | null>(null);
  let loading = $state(true);
  let original = $state(false);
  let marks = $state<{ bookmarks: Bookmark | null; reading: Bookmark | null }>({ bookmarks: null, reading: null });
  let busy = $state(false);
  let actionError = $state('');
  let body: HTMLElement | undefined = $state();
  // The contents sit beside the article on wide screens; above it, collapsed, on narrow ones.
  const wide = matchMedia('(min-width: 1101px)').matches;

  $effect(() => {
    const t = target;
    if (!t) return;
    const ctl = new AbortController();
    loading = true;
    error = null;
    original = false;
    // Never show (or act on) the previous article's bookmarks.
    marks = { bookmarks: null, reading: null };
    content
      .article(t.book, t.path, ctl.signal)
      .then((a) => {
        article = a;
        loading = false;
        document.title = `${a.title} – Lorehouse`;
        queueMicrotask(scrollToHash);
      })
      .catch((err) => {
        if (ctl.signal.aborted) return;
        article = null;
        loading = false;
        error = err instanceof ApiError ? { status: err.status, message: err.message } : { status: 0, message: String(err) };
      });
    return () => ctl.abort();
  });

  $effect(() => {
    void route.hash;
    scrollToHash();
  });

  $effect(() => {
    const a = article;
    if (!a || session.status !== 'signed-in') return;
    const ctl = new AbortController();
    request<typeof marks>(`/api/me/bookmarks/check?${new URLSearchParams({ book: a.book, path: a.path })}`, {
      cache: 'no-store',
      signal: ctl.signal,
    })
      .then((m) => {
        if (article === a) marks = m;
      })
      .catch(() => {});
    return () => ctl.abort();
  });

  function scrollToHash() {
    if (!route.hash || !body) return;
    const el = document.getElementById(decodeURIComponent(route.hash.slice(1)));
    el?.scrollIntoView();
  }

  // History is recorded once per article after it renders, and only when
  // the session is known: on a fresh page load the article can arrive first.
  // The server ignores it while history is paused.
  let recorded = '';
  $effect(() => {
    const a = article;
    if (!a || session.status !== 'signed-in') return;
    const key = `${a.version}/${a.path}`;
    if (key === recorded) return;
    recorded = key;
    send('POST', '/api/me/history', { book: a.version, path: a.path, title: a.title }).catch(() => {});
  });

  async function toggle(list: 'bookmarks' | 'reading') {
    if (!article || busy) return;
    actionError = '';
    busy = true;
    const a = article;
    try {
      const existing = marks[list];
      // A bookmark is only ever deleted when it is this article's.
      if (existing && (existing.path !== a.path || existing.book !== packName(a.version))) throw new Error('Reload and try again.');
      let next: Bookmark | null = null;
      if (existing) await send('DELETE', `/api/me/bookmarks/${existing.id}`);
      else next = await send<Bookmark>('POST', '/api/me/bookmarks', { book: a.version, path: a.path, title: a.title, list });
      if (article === a) marks[list] = next;
    } catch (err) {
      actionError = err instanceof Error ? err.message : String(err);
    } finally {
      busy = false;
    }
  }

  const versions = $derived(article && library.loaded ? versionsOf(article.version) : []);
  const newest = $derived(article ? findBook(packName(article.version)) : undefined);
  const isOld = $derived(!!article && !!newest && newest.book !== article.version);
  const originalURL = $derived(article ? `/kiwix/content/${encodeURIComponent(article.version)}/${escapePath(article.path)}` : '');
  const searchTitle = $derived(target ? target.path.replaceAll('_', ' ') : '');
</script>

<div class="reader">
  {#if loading && !article}
    <p class="muted page-msg" aria-live="polite">Loading…</p>
  {:else if error}
    <div class="page-msg">
      {#if error.status === 404}
        <h1>Article not found</h1>
        <p>{error.message}</p>
        <p><a href="/search?{new URLSearchParams({ q: searchTitle, book: target?.book ?? '' })}">Search for “{searchTitle}”</a></p>
      {:else if error.status === 503}
        <h1>Starting up</h1>
        <p>The content server isn’t ready yet. Try again in a few seconds.</p>
      {:else}
        <h1>Couldn’t load the article</h1>
        <p>{error.message}</p>
      {/if}
    </div>
  {:else if article}
    {#if article.toc.length}
      <aside class="toc" aria-label="Contents">
        <details open={wide}>
          <summary>Contents</summary>
          <ol>
            {#each article.toc as h (h.id)}
              <li class="level-{h.level}"><a href="#{encodeURIComponent(h.id)}">{h.title}</a></li>
            {/each}
          </ol>
        </details>
      </aside>
    {/if}

    <article class={{ dimmed: loading }}>
      <div class="tools">
        <span class="version">
          {findBook(article.version)?.title ?? article.book}
          {#if versionDate(article.version)}· {versionDate(article.version)}{/if}
          {#if versions.length > 1}
            · switch to
            {#each versions.filter((v) => v.book !== article?.version) as v, i (v.book)}
              {i ? ', ' : ''}<a href={wikiURL(v.latest ? bookName(v) : v.book, article.path)}>{versionDate(v.book) || v.book}</a>
            {/each}
          {/if}
        </span>
        <span class="actions">
          {#if session.status === 'signed-in'}
            <button class={['chip', { on: !!(marks.bookmarks) }]} aria-pressed={!!marks.bookmarks} onclick={() => toggle('bookmarks')} disabled={busy}>
              {marks.bookmarks ? '★ Bookmarked' : '☆ Bookmark'}
            </button>
            <button class={['chip', { on: !!(marks.reading) }]} aria-pressed={!!marks.reading} onclick={() => toggle('reading')} disabled={busy}>
              {marks.reading ? '✓ On reading list' : '+ Read later'}
            </button>
          {:else if session.status === 'signed-out'}
            <a class="chip" href={loginURL()}>Sign in to bookmark</a>
          {/if}
          <details class="display">
            <summary class="chip" aria-label="Display settings">Aa</summary>
            <div class="panel">
              <label
                >Theme
                <select value={prefs.theme} onchange={(e) => savePrefs({ theme: (e.target as HTMLSelectElement).value as 'system' })}>
                  <option value="system">System</option>
                  <option value="light">Light</option>
                  <option value="dark">Dark</option>
                </select>
              </label>
              <label
                >Text size
                <span class="stepper">
                  <button onclick={() => savePrefs({ font_size: Math.max(14, prefs.font_size - 1) })} aria-label="Smaller text">−</button>
                  {prefs.font_size}
                  <button onclick={() => savePrefs({ font_size: Math.min(24, prefs.font_size + 1) })} aria-label="Larger text">+</button>
                </span>
              </label>
              <label
                >Width
                <select value={prefs.width} onchange={(e) => savePrefs({ width: (e.target as HTMLSelectElement).value as 'normal' })}>
                  <option value="narrow">Narrow</option>
                  <option value="normal">Normal</option>
                  <option value="wide">Wide</option>
                </select>
              </label>
            </div>
          </details>
          <button class="chip" onclick={() => (original = !original)} aria-pressed={original}>
            {original ? 'Clean view' : 'Original view'}
          </button>
        </span>
      </div>

      {#if actionError}<p class="banner" role="alert">{actionError}</p>{/if}
      {#if isOld && newest}
        <p class="banner">
          You’re reading the {versionDate(article.version)} version.
          <a href={wikiURL(bookName(newest), article.path)}>Open the newest</a>
        </p>
      {/if}
      {#if article.redirected_from}
        <p class="redirect">Redirected from {article.redirected_from.replaceAll('_', ' ')}</p>
      {/if}

      <h1>{article.title}</h1>
      {#if original}
        <!-- kiwix-serve's own rendering, sandboxed: never allow-same-origin. -->
        <iframe class="original" title="Original page" src={originalURL} sandbox="allow-scripts allow-popups"></iframe>
      {:else}
        <!-- Sanitized server-side; links point at /wiki/ and /kiwix/raw/. -->
        <div class="article-body" bind:this={body}>{@html article.html}</div>
      {/if}

      <footer class="source">
        {#if article.attribution}<p>{article.attribution}</p>{/if}
        <p>
          {#if article.source_url}<a href={article.source_url} rel="noreferrer nofollow">Source</a>{/if}
          {#if article.license}
            · {#if article.license.url}<a href={article.license.url} rel="noreferrer nofollow">{article.license.name}</a
              >{:else}{article.license.name}{/if}
          {/if}
        </p>
      </footer>
    </article>
  {/if}
</div>

<style>
  .reader {
    display: grid;
    grid-template-columns: minmax(0, 1fr) minmax(0, var(--reader-width, 46rem)) minmax(0, 1fr);
    gap: 2rem;
    padding: 1.5rem 1.25rem 4rem;
  }

  article {
    grid-column: 2;
    min-width: 0;
    font-size: var(--reader-size, 18px);
  }

  .dimmed {
    opacity: 0.6;
  }

  .page-msg {
    grid-column: 2;
  }

  .toc {
    grid-column: 1;
    justify-self: end;
    width: 100%;
    max-width: 16rem;
  }

  .toc details {
    position: sticky;
    top: 4.5rem;
    max-height: calc(100vh - 6rem);
    overflow: auto;
    font-size: 0.9rem;
  }

  .toc summary {
    font-weight: 600;
    cursor: pointer;
    margin-bottom: 0.4rem;
  }

  .toc ol {
    list-style: none;
    padding: 0;
    margin: 0;
  }

  .toc li {
    padding: 0.15rem 0;
  }

  .toc .level-3 {
    padding-left: 0.9rem;
  }

  .toc .level-4,
  .toc .level-5,
  .toc .level-6 {
    padding-left: 1.8rem;
  }

  .toc a {
    color: var(--muted);
    text-decoration: none;
  }

  .toc a:hover {
    color: var(--accent);
  }

  @media (max-width: 1100px) {
    .reader {
      grid-template-columns: minmax(0, 1fr);
      max-width: var(--reader-width, 46rem);
      margin: 0 auto;
    }

    article,
    .page-msg,
    .toc {
      grid-column: 1;
    }

    .toc {
      justify-self: stretch;
      max-width: none;
    }

    .toc details {
      position: static;
      max-height: none;
      padding: 0.6rem 0.9rem;
      border: 1px solid var(--border);
      border-radius: 0.6rem;
      background: var(--card);
    }

    .toc details:not([open]) summary {
      margin: 0;
    }
  }

  .tools {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 0.6rem;
    font-size: 0.85rem;
    color: var(--muted);
  }

  .actions {
    display: flex;
    flex-wrap: wrap;
    gap: 0.4rem;
    align-items: center;
  }

  .display {
    position: relative;
  }

  .display summary {
    list-style: none;
  }

  .display summary::-webkit-details-marker {
    display: none;
  }

  .panel {
    position: absolute;
    right: 0;
    z-index: 10;
    display: grid;
    gap: 0.6rem;
    min-width: 14rem;
    margin-top: 0.3rem;
    padding: 0.8rem;
    background: var(--card);
    border: 1px solid var(--border);
    border-radius: 0.6rem;
    box-shadow: 0 8px 24px var(--shadow);
    color: var(--fg);
  }

  .panel label {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 0.6rem;
  }

  .stepper button {
    width: 1.8rem;
    padding: 0.1rem;
  }

  .banner {
    padding: 0.6rem 0.9rem;
    border-radius: 0.5rem;
    background: var(--warn-bg);
  }

  .redirect {
    color: var(--muted);
    font-size: 0.9rem;
    margin: 0.6rem 0 0;
  }

  h1 {
    font-family: var(--serif);
    font-size: 2.1em;
    line-height: 1.2;
    margin: 0.6rem 0 1rem;
  }

  .original {
    width: 100%;
    height: 80vh;
    border: 1px solid var(--border);
    border-radius: 0.5rem;
    background: white;
  }

  .source {
    margin-top: 3rem;
    padding-top: 1rem;
    border-top: 1px solid var(--border);
    color: var(--muted);
    font-size: 0.85rem;
  }
</style>
