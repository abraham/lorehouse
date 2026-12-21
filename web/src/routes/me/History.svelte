<script lang="ts">
  import { formatTime, request } from '../../lib/api';
  import { send, session } from '../../lib/session.svelte';
  import type { HistoryEntry } from '../../lib/types';

  const pageSize = 100;
  let entries = $state<HistoryEntry[]>([]);
  let paused = $state(false);
  let more = $state(false);
  let loaded = $state(false);
  let error = $state('');
  let loading = $state(false);
  let filter = $state('');

  // The next page starts after the last entry shown; several views can share a second.
  async function load(after?: HistoryEntry) {
    loading = true;
    try {
      const q = new URLSearchParams({ limit: String(pageSize) });
      if (after) {
        q.set('before', String(after.viewed_at));
        q.set('before_id', String(after.id));
      }
      const r = await request<{ history: HistoryEntry[]; paused: boolean }>(`/api/me/history?${q}`, {
        cache: 'no-store',
      });
      entries = after ? [...entries, ...r.history] : r.history;
      paused = r.paused;
      more = r.history.length === pageSize;
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    }
    loading = false;
    loaded = true;
  }

  $effect(() => {
    load();
  });

  function dayStart(unix: number): number {
    const d = new Date(unix * 1000);
    d.setHours(0, 0, 0, 0);
    return d.getTime() / 1000;
  }

  // Grouped by local day, newest first.
  const days = $derived.by(() => {
    const f = filter.trim().toLowerCase();
    const groups = new Map<number, HistoryEntry[]>();
    for (const e of entries) {
      if (f && !e.title.toLowerCase().includes(f)) continue;
      const d = dayStart(e.viewed_at);
      groups.set(d, [...(groups.get(d) ?? []), e]);
    }
    return [...groups.entries()];
  });

  function dayLabel(start: number): string {
    const today = dayStart(Date.now() / 1000);
    if (start === today) return 'Today';
    if (start === today - 86400) return 'Yesterday';
    return new Date(start * 1000).toLocaleDateString(undefined, {
      weekday: 'long',
      year: 'numeric',
      month: 'long',
      day: 'numeric',
    });
  }

  async function act(fn: () => Promise<void>) {
    error = '';
    try {
      await fn();
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    }
  }

  const removeEntry = (e: HistoryEntry) =>
    act(async () => {
      await send('DELETE', `/api/me/history/${e.id}`);
      entries = entries.filter((x) => x.id !== e.id);
    });

  const removeDay = (start: number) =>
    act(async () => {
      // Day boundaries are computed in local time, so a DST day still works.
      const next = new Date(start * 1000);
      next.setDate(next.getDate() + 1);
      const end = next.getTime() / 1000;
      await send('DELETE', `/api/me/history?from=${start}&to=${end}`);
      entries = entries.filter((x) => x.viewed_at < start || x.viewed_at >= end);
    });

  const clearAll = () =>
    act(async () => {
      if (!confirm('Delete your whole history?')) return;
      await send('DELETE', '/api/me/history');
      entries = [];
      more = false;
    });

  const togglePause = () =>
    act(async () => {
      const r = await send<{ paused: boolean }>('PUT', '/api/me/history/paused', { paused: !paused });
      paused = r.paused;
      if (session.me) session.me.history_paused = r.paused;
    });
</script>

<div class="controls">
  <input type="search" placeholder="Filter" aria-label="Filter history" bind:value={filter} />
  <button class="secondary" onclick={togglePause} aria-pressed={paused}>
    {paused ? 'Resume history' : 'Pause history'}
  </button>
  {#if entries.length}<button class="secondary danger" onclick={clearAll}>Clear all</button>{/if}
</div>
{#if paused}<p class="banner">History is paused: articles you read aren’t recorded.</p>{/if}
{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if loaded && entries.length === 0}<p class="muted">No history.</p>{/if}

{#each days as [start, list] (start)}
  <section>
    <h2>
      {dayLabel(start)}
      <button class="link danger small" onclick={() => removeDay(start)}>Delete day</button>
    </h2>
    <ul class="items">
      {#each list as e (e.id)}
        <li>
          <span class="time">{formatTime(e.viewed_at)}</span>
          <a href={e.url}>{e.title}</a>
          <button class="link danger small" aria-label="Delete {e.title} from history" onclick={() => removeEntry(e)}>
            ×
          </button>
        </li>
      {/each}
    </ul>
  </section>
{/each}
{#if more}
  <!-- A second click while a page loads would add that page twice. -->
  <button class="secondary" onclick={() => loading || load(entries[entries.length - 1])} disabled={loading}>
    Older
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

  h2 {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    font-size: 1rem;
    margin: 1.5rem 0 0.4rem;
  }

  .items {
    list-style: none;
    padding: 0;
    margin: 0;
  }

  .items li {
    display: flex;
    gap: 0.8rem;
    align-items: baseline;
    padding: 0.3rem 0;
  }

  .items a {
    flex: 1;
  }

  .time {
    color: var(--muted);
    font-size: 0.85rem;
    font-variant-numeric: tabular-nums;
  }

  .small {
    font-size: 0.85rem;
  }

  .banner {
    padding: 0.6rem 0.9rem;
    border-radius: 0.5rem;
    background: var(--warn-bg);
  }
</style>
