<script lang="ts">
  // Full-text results. A search always names one collection: kiwix-serve can't
  // search collections in different languages together (the API answers 400).
  import { content } from '../lib/api';
  import {
    collectionName,
    currentCollections,
    defaultCollection,
    findCollection,
    library,
    loadCollections,
  } from '../lib/collections.svelte';
  import { Remote } from '../lib/remote.svelte';
  import { navigate, param, route } from '../lib/router.svelte';
  import type { SearchHit } from '../lib/types';
  import RemoteContent from '../components/RemoteContent.svelte';

  // next is where the next page starts: past every hit received, kept or not.
  type Results = { hits: SearchHit[]; total: number; next: number };

  const pageSize = 20;
  const q = $derived((void route.search, param('q')));
  const urlCollection = $derived((void route.search, param('collection')));
  const collection = $derived(urlCollection || defaultCollection());
  const results = new Remote<Results>();

  // Each query (or collection) cancels the previous one's requests, so a slow
  // answer to an earlier search can't replace the current results.
  $effect(() => {
    if (!q || !collection) return;
    load();
    // The next query, or leaving the page, cancels this one's requests.
    return () => results.reset();
  });

  /** The first page, or the one after the results so far. */
  function load(before?: Results) {
    const start = before?.next ?? 0;
    return results.run(async (signal) => {
      const { results: page, total } = await content.search(q, collection, start, pageSize, signal);
      return {
        hits: unique([...(before?.hits ?? []), ...page]),
        total,
        // An empty page short of the total ends the paging: asking again would
        // get the same empty page.
        next: page.length ? start + page.length : total,
      };
    });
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
  {#if library.data}
    <div class="scope">
      Searching in
      <select aria-label="Collection to search" value={collection} onchange={(e) => pick(e.currentTarget.value)}>
        {#each currentCollections() as b (b.collection)}
          <option value={collectionName(b)}>{b.title}{b.flavour ? ` (${b.flavour})` : ''}</option>
        {/each}
      </select>
    </div>
  {/if}

  {#if !q}
    <p class="muted">Type in the search box above.</p>
  {:else if !collection}
    <RemoteContent remote={library} what="the collections" retry={loadCollections} loading="Searching…">
      <p class="muted">No collections are installed yet.</p>
    </RemoteContent>
  {:else}
    <RemoteContent remote={results} what="the results" retry={() => load(results.data)} loading="Searching…" paged>
      {#snippet children({ hits, total, next })}
        {#if hits.length === 0}
          <p class="muted">No results in {findCollection(collection)?.title ?? collection}.</p>
        {:else}
          <p class="muted">{total.toLocaleString()} results</p>
        {/if}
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
          <button class="secondary" onclick={() => load(results.data)} disabled={results.pending}>More results</button>
        {/if}
      {/snippet}
    </RemoteContent>
  {/if}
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
