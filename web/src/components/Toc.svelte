<script lang="ts">
  import { MediaQuery } from 'svelte/reactivity';
  import type { Heading } from '../lib/types';

  let { headings }: { headings: Heading[] } = $props();
  // Open beside the article on wide screens; collapsed above it on narrow ones.
  const wide = new MediaQuery('min-width: 1101px');
</script>

<details open={wide.current}>
  <summary>Contents</summary>
  <ol>
    {#each headings as h (h.id)}
      <li class="level-{h.level}"><a href="#{encodeURIComponent(h.id)}">{h.title}</a></li>
    {/each}
  </ol>
</details>

<style>
  details {
    position: sticky;
    top: 4.5rem;
    max-height: calc(100vh - 6rem);
    overflow: auto;
    font-size: 0.9rem;
  }

  summary {
    font-weight: 600;
    cursor: pointer;
    margin-bottom: 0.4rem;
  }

  ol {
    list-style: none;
    padding: 0;
    margin: 0;
  }

  li {
    padding: 0.15rem 0;
  }

  .level-3 {
    padding-left: 0.9rem;
  }

  .level-4,
  .level-5,
  .level-6 {
    padding-left: 1.8rem;
  }

  a {
    color: var(--muted);
    text-decoration: none;
  }

  a:hover {
    color: var(--accent);
  }

  @media (max-width: 1100px) {
    details {
      position: static;
      max-height: none;
      padding: 0.6rem 0.9rem;
      border: 1px solid var(--border);
      border-radius: 0.6rem;
      background: var(--card);
    }

    details:not([open]) summary {
      margin: 0;
    }
  }
</style>
