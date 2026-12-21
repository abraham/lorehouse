<script lang="ts">
  // Full-text results. A search always names one collection: kiwix-serve can't
  // search collections in different languages together (the API answers 400).
  import { content } from '../lib/api';
  import { collectionName, defaultCollection, findCollection, library } from '../lib/collections.svelte';
  import { navigate, param, route } from '../lib/router.svelte';
  import type { SearchHit } from '../lib/types';

  const pageSize = 20;
  const q = $derived((void route.search, param('q')));
  const urlCollection = $derived((void route.search, param('collection')));
  const collection = $derived(library.loaded ? urlCollection || defaultCollection() : '');
  let hits = $state<SearchHit[]>([]);
  let total = $state(0);
  // Where the next page starts: past every hit received, kept or not.
  let next = $state(0);
  let loading = $state(false);
  let error = $state('');

  // Each query (or collection) cancels the previous one's requests, so a slow
  // answer to an earlier search can't replace the current results.
  let current: AbortController | undefined;

  $effect(() => {
    if (!q || !collection) return;
    const ctl = new AbortController();
    current = ctl;
    hits = [];
    total = 0;
    next = 0;
    load(0);
    // The next query, or leaving the page, cancels this one's requests.
    return () => {
      ctl.abort();
      loading = false;
    };
  });

  async function load(start: number) {
    const ctl = current;
    if (!ctl) return;
    loading = true;
    error = '';
    try {
      const res = await content.search(q, collection, start, pageSize, ctl.signal);
      if (ctl.signal.aborted) return;
      hits = unique(start === 0 ? res.results : [...hits, ...res.results]);
      total = res.total;
      // An empty page short of the total ends the paging: asking again would
      // get the same empty page.
      next = res.results.length ? start + res.results.length : total;
    } catch (err) {
      if (ctl.signal.aborted) return;
      error = err instanceof Error ? err.message : String(err);
    } finally {
      if (!ctl.signal.aborted) loading = false;
    }
  }

  const key = (h: SearchHit) => `${h.collection}/${h.path}`;

  // The index shifts between page requests, so a hit can come back on the
  // next page too: it's listed once.
  function unique(list: SearchHit[]): SearchHit[] {
    const seen = new Set<string>();
    return list.filter((h) => !seen.has(key(h)) && seen.add(key(h)));
  }

  function pick(to: string) {
    navigate(`/search?${new URLSearchParams({ q, collection: to })}`, { keepFocus: true });
  }

  // On a result, ↑↓ move to the next or previous one; elsewhere the arrow
  // keys keep scrolling the page.
  function onKey(event: KeyboardEvent & { currentTarget: HTMLAnchorElement }) {
    if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
    const links = [
      ...(event.currentTarget.closest('ol')?.querySelectorAll<HTMLAnchorElement>(':scope > li > a') ?? []),
    ];
    const at = links.indexOf(event.currentTarget);
    event.preventDefault();
    links[event.key === 'ArrowDown' ? Math.min(at + 1, links.length - 1) : Math.max(at - 1, 0)]?.focus();
  }
</script>

<svelte:head><title>{q ? `${q} – Lorehouse` : 'Search – Lorehouse'}</title></svelte:head>

<div class="page">
  {#if q}
    <h1>Results for “{q}”</h1>
  {:else}
    <h1>Search</h1>
  {/if}
  {#if library.loaded}
    <div class="scope">
      Searching in
      <select aria-label="Collection to search" value={collection} onchange={(e) => pick(e.currentTarget.value)}>
        {#each library.collections.filter((b) => b.latest) as b (b.collection)}
          <option value={collectionName(b)}>{b.title}{b.flavour ? ` (${b.flavour})` : ''}</option>
        {/each}
      </select>
    </div>
  {/if}

  {#if !q}
    <p class="muted">Type in the search box above.</p>
  {:else if !collection}
    {#if !library.loaded}
      <p class="muted" aria-live="polite">Searching…</p>
    {:else if library.error}
      <p class="error" role="alert">Couldn’t load the collections: {library.error}</p>
    {:else}
      <p class="muted">No collections are installed yet.</p>
    {/if}
  {:else if error}
    <p class="error" role="alert">{error}</p>
  {:else if !loading && hits.length === 0}
    <p class="muted">No results in {findCollection(collection)?.title ?? collection}.</p>
  {:else}
    {#if total}<p class="muted">{total.toLocaleString()} results</p>{/if}
    <ol class="results">
      {#each hits as h (key(h))}
        <li>
          <a href={h.url} onkeydown={onKey}>{h.title}</a>
          <!-- Snippets are sanitized server-side to <b> highlights only. -->
          <!-- eslint-disable-next-line svelte/no-at-html-tags -->
          <p class="snippet">{@html h.snippet}</p>
          <span class="meta">{h.word_count.toLocaleString()} words</span>
        </li>
      {/each}
    </ol>
    {#if next < total}
      <button class="secondary" onclick={() => load(next)} disabled={loading}>More results</button>
    {/if}
  {/if}
  {#if loading}<p class="muted" aria-live="polite">Searching…</p>{/if}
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

  .scope {
    color: var(--muted);
    margin-bottom: 1rem;
  }

  .scope select {
    font: inherit;
    padding: 0.2rem 0.4rem;
    border-radius: 0.4rem;
    border: 1px solid var(--border);
    background: var(--card);
    color: var(--fg);
  }

  .results {
    list-style: none;
    padding: 0;
  }

  .results li {
    padding: 0.8rem 0.6rem;
    border-radius: 0.5rem;
  }

  .results li:focus-within {
    background: var(--hover);
  }

  .results a {
    font-size: 1.1rem;
    font-weight: 600;
  }

  .snippet {
    margin: 0.3rem 0;
    color: var(--fg);
  }

  .snippet :global(b) {
    background: var(--mark);
    font-weight: 600;
  }

  .meta {
    color: var(--muted);
    font-size: 0.85rem;
  }
</style>
