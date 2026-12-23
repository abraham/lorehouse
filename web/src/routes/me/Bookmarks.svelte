<script lang="ts">
  import { request } from '../../lib/api';
  import { Remote } from '../../lib/remote.svelte';
  import type { Bookmark } from '../../lib/types';
  import RemoteContent from '../../components/RemoteContent.svelte';
  import BookmarkItem from './BookmarkItem.svelte';

  let { list }: { list: 'bookmarks' | 'reading' } = $props();
  // Filtering, sorting and paging happen on the server, which checks each
  // bookmark's availability only for the page it returns.
  const pageSize = 50;
  const found = new Remote<{ items: Bookmark[]; total: number }>();
  let filter = $state('');
  let search = $state('');
  let sort = $state<'newest' | 'oldest' | 'title'>('newest');
  let show = $state<'unread' | 'read'>('unread');
  let typing: ReturnType<typeof setTimeout> | undefined;

  function onFilter() {
    const f = filter.trim();
    clearTimeout(typing);
    typing = setTimeout(() => (search = f), 200);
  }

  $effect(() => {
    void [list, show, sort, search];
    load();
    return () => found.reset();
  });

  /** The first page, or the one after the items so far. */
  function load(offset = 0) {
    const q = new URLSearchParams({ list, sort, limit: String(pageSize), offset: String(offset) });
    if (list === 'reading') q.set('read', String(show === 'read'));
    if (search) q.set('q', search);
    return found.run(async (signal) => {
      const r = await request<{ bookmarks: Bookmark[]; total: number }>(`/api/me/bookmarks?${q}`, {
        cache: 'no-store',
        signal,
      });
      // Read now: some may have been removed since the request.
      return { items: offset ? [...(found.data?.items ?? []), ...r.bookmarks] : r.bookmarks, total: r.total };
    });
  }

  const drop = (b: Bookmark) =>
    found.update(({ items, total }) => ({ items: items.filter((x) => x.id !== b.id), total: total - 1 }));

  const replace = (b: Bookmark) =>
    found.update(({ items, total }) => ({ items: items.map((x) => (x.id === b.id ? b : x)), total }));
</script>

<div class="controls">
  {#if list === 'reading'}
    <div class="segmented" role="group" aria-label="Show">
      <button class={{ on: show === 'unread' }} aria-pressed={show === 'unread'} onclick={() => (show = 'unread')}>
        Unread
      </button>
      <button class={{ on: show === 'read' }} aria-pressed={show === 'read'} onclick={() => (show = 'read')}>
        Read
      </button>
    </div>
  {/if}
  <input type="search" placeholder="Filter" aria-label="Filter" bind:value={filter} oninput={onFilter} />
  <select aria-label="Sort" bind:value={sort}>
    <option value="newest">Newest first</option>
    <option value="oldest">Oldest first</option>
    <option value="title">By title</option>
  </select>
</div>

<RemoteContent
  remote={found}
  what={list === 'bookmarks' ? 'your bookmarks' : 'your reading list'}
  retry={() => load(found.data?.items.length)}
  paged
>
  {#snippet children({ items, total })}
    {#if items.length === 0 && search}
      <p class="muted">Nothing matches “{search}”.</p>
    {:else if items.length === 0}
      <p class="muted">
        {#if list === 'bookmarks'}No bookmarks yet. Use ☆ Bookmark on any article.
        {:else if show === 'unread'}Nothing to read. Use + Read later on any article.
        {:else}Nothing marked as read yet.{/if}
      </p>
    {/if}
    <ul class="items">
      {#each items as b (b.id)}
        <BookmarkItem bookmark={b} {list} ondrop={() => drop(b)} onchange={replace} />
      {/each}
    </ul>
    {#if items.length < total}
      <!-- A second click while a page loads would add that page twice. -->
      <button class="secondary" onclick={() => found.pending || load(items.length)} disabled={found.pending}>
        More ({total - items.length})
      </button>
    {/if}
  {/snippet}
</RemoteContent>

<style>
  .controls {
    display: flex;
    gap: 0.6rem;
    flex-wrap: wrap;
    margin-bottom: 1rem;
  }

  .controls input {
    flex: 1;
    min-width: 10rem;
  }

  .items {
    list-style: none;
    padding: 0;
  }
</style>
