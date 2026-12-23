<script lang="ts">
  // One row of the bookmarks or the reading list. Each has its own requests,
  // so a slow or failed one doesn't hold up (or hide) another's.
  import { formatDate } from '../../lib/api';
  import { Action } from '../../lib/remote.svelte';
  import { send } from '../../lib/session.svelte';
  import type { Bookmark } from '../../lib/types';

  let {
    bookmark: b,
    list,
    ondrop,
    onchange,
  }: {
    bookmark: Bookmark;
    list: 'bookmarks' | 'reading';
    /** It's no longer in this list. */
    ondrop: () => void;
    onchange: (updated: Bookmark) => void;
  } = $props();

  const moving = new Action();
  const noting = new Action();
  let input: HTMLInputElement | undefined = $state();

  async function remove() {
    if (await moving.perform(() => send('DELETE', `/api/me/bookmarks/${b.id}`))) ondrop();
  }

  async function setRead(read: boolean) {
    if (await moving.perform(() => send('PATCH', `/api/me/bookmarks/${b.id}`, { read }))) ondrop(); // to the other tab
  }

  // Not perform: a note edited again while the last edit saves still has to be saved.
  const saveNote = (note: string) =>
    noting.run(async (signal) => {
      const updated = await send<Bookmark>('PATCH', `/api/me/bookmarks/${b.id}`, { note });
      if (!signal.aborted) onchange(updated);
      return 'Note saved.';
    });
</script>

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
      bind:this={input}
      onchange={(e) => e.currentTarget.value !== b.note && saveNote(e.currentTarget.value)}
    />
    {#if noting.error}
      <p class="error" role="alert">
        Couldn’t save the note: {noting.error.message}
        <button class="link" onclick={() => input && saveNote(input.value)}>Try again</button>
      </p>
    {:else if noting.pending || noting.data}
      <p class="saved" role="status">{noting.pending ? 'Saving…' : noting.data}</p>
    {/if}
  {/if}
  <div class="buttons">
    {#if list === 'reading'}
      <button class="link" onclick={() => setRead(!b.read_at)} disabled={moving.pending}>
        {b.read_at ? 'Mark unread' : 'Mark read'}
      </button>
    {/if}
    <button class="link danger" onclick={remove} disabled={moving.pending}>Remove</button>
  </div>
  {#if moving.error}<p class="error" role="alert">{moving.error.message}</p>{/if}
</li>

<style>
  li {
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

  .saved,
  .error {
    margin: 0.3rem 0 0;
    font-size: 0.85rem;
  }

  .saved {
    color: var(--muted);
  }
</style>
