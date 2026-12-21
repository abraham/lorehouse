<script lang="ts">
  import { formatDate, request } from '../../lib/api';
  import { send } from '../../lib/session.svelte';
  import type { Bookmark } from '../../lib/types';

  let { list }: { list: 'bookmarks' | 'reading' } = $props();
  // Filtering, sorting and paging happen on the server, which checks each
  // bookmark's availability only for the page it returns.
  const pageSize = 50;
  let items = $state<Bookmark[]>([]);
  let total = $state(0);
  let loaded = $state(false);
  let error = $state('');
  let loading = $state(false);
  let filter = $state('');
  let search = $state('');
  let sort = $state<'newest' | 'oldest' | 'title'>('newest');
  let show = $state<'unread' | 'read'>('unread');
  let current: AbortController | undefined;
  let typing: ReturnType<typeof setTimeout> | undefined;

  function onFilter() {
    const f = filter.trim();
    clearTimeout(typing);
    typing = setTimeout(() => (search = f), 200);
  }

  $effect(() => {
    void [list, show, sort, search];
    current?.abort();
    current = new AbortController();
    items = [];
    total = 0;
    load(0);
  });

  async function load(offset: number) {
    const ctl = current;
    if (!ctl) return;
    loading = true;
    const q = new URLSearchParams({ list, sort, limit: String(pageSize), offset: String(offset) });
    if (list === 'reading') q.set('read', String(show === 'read'));
    if (search) q.set('q', search);
    error = '';
    try {
      const r = await request<{ bookmarks: Bookmark[]; total: number }>(`/api/me/bookmarks?${q}`, {
        cache: 'no-store',
        signal: ctl.signal,
      });
      if (ctl.signal.aborted) return;
      items = offset ? [...items, ...r.bookmarks] : r.bookmarks;
      total = r.total;
      loaded = true;
    } catch (err) {
      if (!ctl.signal.aborted) error = err instanceof Error ? err.message : String(err);
    } finally {
      if (ctl === current) loading = false;
    }
  }

  async function act(fn: () => Promise<void>) {
    error = '';
    try {
      await fn();
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    }
  }

  const remove = (b: Bookmark) =>
    act(async () => {
      await send('DELETE', `/api/me/bookmarks/${b.id}`);
      items = items.filter((x) => x.id !== b.id);
      total--;
    });

  const setRead = (b: Bookmark, read: boolean) =>
    act(async () => {
      await send('PATCH', `/api/me/bookmarks/${b.id}`, { read });
      items = items.filter((x) => x.id !== b.id); // it moves to the other tab
      total--;
    });

  const saveNote = (b: Bookmark, note: string) =>
    act(async () => {
      if (note === b.note) return;
      const updated = await send<Bookmark>('PATCH', `/api/me/bookmarks/${b.id}`, { note });
      items = items.map((x) => (x.id === b.id ? updated : x));
    });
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

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if loaded && items.length === 0 && search}
  <p class="muted">Nothing matches “{search}”.</p>
{:else if loaded && items.length === 0}
  <p class="muted">
    {#if list === 'bookmarks'}No bookmarks yet. Use ☆ Bookmark on any article.
    {:else if show === 'unread'}Nothing to read. Use + Read later on any article.
    {:else}Nothing marked as read yet.{/if}
  </p>
{/if}

<ul class="items">
  {#each items as b (b.id)}
    <li>
      <div class="head">
        {#if b.availability === 'missing'}
          <span class="title gone">{b.title}</span>
        {:else}
          <a class="title" href={b.url}>{b.title}</a>
        {/if}
        <span class="meta">
          {formatDate(b.created_at)}
          {#if b.availability === 'version'}· from the {b.version} version; not in the newest{/if}
          {#if b.availability === 'missing'}· no longer available{/if}
        </span>
      </div>
      {#if list === 'bookmarks'}
        <input
          class="note"
          placeholder="Add a note"
          aria-label="Note for {b.title}"
          value={b.note}
          onchange={(e) => saveNote(b, e.currentTarget.value)}
        />
      {/if}
      <div class="buttons">
        {#if list === 'reading'}
          <button class="link" onclick={() => setRead(b, !b.read_at)}>{b.read_at ? 'Mark unread' : 'Mark read'}</button>
        {/if}
        <button class="link danger" onclick={() => remove(b)}>Remove</button>
      </div>
    </li>
  {/each}
</ul>
{#if items.length < total}
  <!-- A second click while a page loads would add that page twice. -->
  <button class="secondary" onclick={() => loading || load(items.length)} disabled={loading}>
    More ({total - items.length})
  </button>
{/if}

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

  .items li {
    padding: 0.8rem 0;
    border-bottom: 1px solid var(--border);
  }

  .title {
    font-weight: 600;
  }

  .gone {
    color: var(--muted);
    text-decoration: line-through;
  }

  .meta {
    display: block;
    color: var(--muted);
    font-size: 0.85rem;
  }

  .note {
    width: 100%;
    margin-top: 0.4rem;
    font-size: 0.9rem;
  }

  .buttons {
    display: flex;
    gap: 1rem;
    margin-top: 0.3rem;
    font-size: 0.9rem;
  }
</style>
