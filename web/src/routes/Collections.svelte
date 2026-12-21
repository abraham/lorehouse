<script lang="ts">
  // Every installed collection, newest version only, grouped by language. A title
  // opens the collection's main page.
  import { formatBytes, wikiURL } from '../lib/api';
  import { collectionName, collectionsByLanguage, library, versionDate } from '../lib/collections.svelte';
  import type { Collection } from '../lib/types';

  const groups = $derived(library.loaded ? collectionsByLanguage() : []);

  function meta(b: Collection): string {
    const articles = `${b.article_count.toLocaleString()} ${b.article_count === 1 ? 'article' : 'articles'}`;
    return [articles, versionDate(b.collection) || b.date, formatBytes(b.size_bytes)].join(' · ');
  }
</script>

<svelte:head><title>Collections – Lorehouse</title></svelte:head>

<div class="page">
  <h1>Collections</h1>
  {#if !library.loaded}
    <p class="muted" aria-live="polite">Loading…</p>
  {:else if library.error}
    <p class="error" role="alert">The library couldn’t be loaded: {library.error}</p>
  {:else if groups.length === 0}
    <p class="muted">No collections are installed yet. Admins add packs in Settings.</p>
  {:else}
    {#each groups as [language, collections] (language)}
      <section>
        <h2>{language}</h2>
        <ul>
          {#each collections as b (b.collection)}
            <li>
              <a class="title" href={wikiURL(collectionName(b))}>{b.title}</a>
              {#if b.flavour}<span class="flavour">{b.flavour}</span>{/if}
              {#if b.description}<p class="description">{b.description}</p>{/if}
              <p class="meta">{meta(b)}</p>
            </li>
          {/each}
        </ul>
      </section>
    {/each}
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
    margin: 0 0 1rem;
  }

  h2 {
    font-size: 1rem;
    color: var(--muted);
    margin: 1.5rem 0 0.5rem;
  }

  ul {
    list-style: none;
    margin: 0;
    padding: 0;
  }

  li {
    padding: 0.8rem 0;
    border-bottom: 1px solid var(--border);
  }

  .title {
    font-size: 1.1rem;
    font-weight: 600;
  }

  .flavour {
    margin-left: 0.4rem;
    padding: 0.05rem 0.45rem;
    border: 1px solid var(--border);
    border-radius: 999px;
    color: var(--muted);
    font-size: 0.8rem;
  }

  .description {
    margin: 0.3rem 0 0;
  }

  .meta {
    margin: 0.3rem 0 0;
    color: var(--muted);
    font-size: 0.85rem;
  }
</style>
