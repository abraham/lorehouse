<script lang="ts">
  import { ApiError, content, escapePath, parseWikiPath, wikiURL } from '../lib/api';
  import {
    collectionName,
    findCollection,
    library,
    packName,
    versionDate,
    versionsOf,
  } from '../lib/collections.svelte';
  import { loginURL, route } from '../lib/router.svelte';
  import { send, session } from '../lib/session.svelte';
  import type { Article } from '../lib/types';
  import BookmarkButtons from '../components/BookmarkButtons.svelte';
  import DisplayMenu from '../components/DisplayMenu.svelte';
  import Toc from '../components/Toc.svelte';

  const target = $derived(parseWikiPath(route.path));
  let article = $state<Article | null>(null);
  let error = $state<{ status: number; message: string } | null>(null);
  let loading = $state(true);
  let original = $state(false);
  let actionError = $state('');
  let body: HTMLElement | undefined = $state();

  $effect(() => {
    const t = target;
    if (!t) {
      // /wiki/ alone, or a path that isn't valid percent-encoding.
      article = null;
      loading = false;
      error = { status: 404, message: 'This address doesn’t name an article.' };
      return;
    }
    const ctl = new AbortController();
    loading = true;
    error = null;
    original = false;
    content
      .article(t.collection, t.path, ctl.signal)
      .then((a) => {
        if (ctl.signal.aborted) return; // another article was opened meanwhile
        article = a;
        loading = false;
        queueMicrotask(scrollToHash);
      })
      .catch((err) => {
        if (ctl.signal.aborted) return;
        article = null;
        loading = false;
        error =
          err instanceof ApiError ? { status: err.status, message: err.message } : { status: 0, message: String(err) };
      });
    return () => ctl.abort();
  });

  $effect(() => {
    void route.hash;
    scrollToHash();
  });

  function scrollToHash() {
    if (!route.hash || !body) return;
    let id = route.hash.slice(1);
    try {
      id = decodeURIComponent(id);
    } catch {
      // not valid percent-encoding: look it up as typed
    }
    document.getElementById(id)?.scrollIntoView();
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
    send('POST', '/api/me/history', { collection: a.version, path: a.path, title: a.title }).catch(() => {}); // best effort
  });

  const versions = $derived(article && library.loaded ? versionsOf(article.version) : []);
  const newest = $derived(article ? findCollection(packName(article.version)) : undefined);
  const isOld = $derived(!!article && !!newest && newest.collection !== article.version);
  const originalURL = $derived(
    article ? `/kiwix/content/${encodeURIComponent(article.version)}/${escapePath(article.path)}` : '',
  );
  const searchTitle = $derived(target ? target.path.replaceAll('_', ' ') : '');
  // While an article loads, its URL names it, so the tab and the page-change
  // announcement don't wait for (or show the last article's) title.
  const urlTitle = $derived(target ? searchTitle || (findCollection(target.collection)?.title ?? '') : '');
  const title = $derived(
    loading && urlTitle ? urlTitle : article ? article.title : error?.status === 404 ? 'Article not found' : '',
  );
</script>

<svelte:head><title>{title ? `${title} – Lorehouse` : 'Lorehouse'}</title></svelte:head>

<div class="reader">
  {#if loading && !article}
    <p class="muted page-msg" aria-live="polite">Loading…</p>
  {:else if error}
    <div class="page-msg">
      {#if error.status === 404}
        <h1>Article not found</h1>
        <p>{error.message}</p>
        {#if searchTitle}
          <p>
            <a href="/search?{new URLSearchParams({ q: searchTitle, collection: target?.collection ?? '' })}">
              Search for “{searchTitle}”
            </a>
          </p>
        {/if}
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
        <Toc headings={article.toc} />
      </aside>
    {/if}

    <article class={{ dimmed: loading }}>
      <div class="tools">
        <span class="version">
          {findCollection(article.version)?.title ?? article.collection}
          {#if versionDate(article.version)}· {versionDate(article.version)}{/if}
          {#if versions.length > 1}
            · switch to
            {#each versions.filter((v) => v.collection !== article?.version) as v, i (v.collection)}
              {i ? ', ' : ''}<a href={wikiURL(v.latest ? collectionName(v) : v.collection, article.path)}>
                {versionDate(v.collection) || v.collection}
              </a>
            {/each}
          {/if}
        </span>
        <span class="actions">
          {#if session.status === 'signed-in'}
            <BookmarkButtons article={loading ? null : article} bind:error={actionError} />
          {:else if session.status === 'signed-out'}
            <a class="chip" href={loginURL()}>Sign in to bookmark</a>
          {/if}
          <DisplayMenu />
          <button class="chip" onclick={() => (original = !original)} aria-pressed={original}>
            {original ? 'Clean view' : 'Original view'}
          </button>
        </span>
      </div>

      {#if actionError}<p class="banner" role="alert">{actionError}</p>{/if}
      {#if isOld && newest}
        <p class="banner">
          You’re reading the {versionDate(article.version)} version.
          <a href={wikiURL(collectionName(newest), article.path)}>Open the newest</a>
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
        <!-- eslint-disable-next-line svelte/no-at-html-tags -->
        <div class="article-body" bind:this={body}>{@html article.html}</div>
      {/if}

      <footer class="source">
        {#if article.attribution}<p>{article.attribution}</p>{/if}
        <p>
          {#if article.source_url}<a href={article.source_url} rel="noreferrer nofollow">Source</a>{/if}
          {#if article.license}
            · {#if article.license.url}<a href={article.license.url} rel="noreferrer nofollow">
                {article.license.name}
              </a>{:else}{article.license.name}{/if}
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
