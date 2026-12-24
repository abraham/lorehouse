<script lang="ts">
  // The installed packs, grouped by language. A title opens the pack's main page.
  import { formatBytes, wikiURL } from '../lib/api';
  import { library, loadLibrary, packsByLanguage, versionDate } from '../lib/packs.svelte';
  import type { Pack } from '../lib/types';
  import RemoteContent from '../components/RemoteContent.svelte';

  const groups = $derived(packsByLanguage());

  function meta(p: Pack): string {
    const articles = `${p.article_count.toLocaleString()} ${p.article_count === 1 ? 'article' : 'articles'}`;
    return [articles, versionDate(p.version) || p.date, formatBytes(p.size_bytes)].join(' · ');
  }
</script>

<svelte:head><title>Library – Lorehouse</title></svelte:head>

<div class="page">
  <h1>Library</h1>
  <RemoteContent remote={library} what="the library" retry={loadLibrary}>
    {#each groups as [language, packs] (language)}
      <section>
        <h2>{language}</h2>
        <ul>
          {#each packs as p (p.pack)}
            <li>
              <a class="title" href={wikiURL(p.pack)}>{p.title}</a>
              {#if p.flavour}<span class="flavour">{p.flavour}</span>{/if}
              {#if p.description}<p class="description">{p.description}</p>{/if}
              <p class="meta">{meta(p)}</p>
            </li>
          {/each}
        </ul>
      </section>
    {:else}
      <p class="muted">No packs are installed yet. Admins add packs in Settings.</p>
    {/each}
  </RemoteContent>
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
