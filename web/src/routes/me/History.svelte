<script lang="ts">
  import { formatTime, request } from '../../lib/api';
  import { Action, Remote } from '../../lib/remote.svelte';
  import { send, session } from '../../lib/session.svelte';
  import type { HistoryEntry } from '../../lib/types';
  import ActionStatus from '../../components/ActionStatus.svelte';
  import RemoteContent from '../../components/RemoteContent.svelte';

  const pageSize = 100;
  const history = new Remote<{ entries: HistoryEntry[]; paused: boolean; more: boolean }>();
  const action = new Action();
  const entries = $derived(history.data?.entries ?? []);
  const paused = $derived(history.data?.paused ?? false);
  let filter = $state('');

  // The next page starts after the last entry; several views can share a second.
  function load(after?: HistoryEntry) {
    return history.run(async (signal) => {
      const q = new URLSearchParams({ limit: String(pageSize) });
      if (after) {
        q.set('before', String(after.viewed_at));
        q.set('before_id', String(after.id));
      }
      const r = await request<{ history: HistoryEntry[]; paused: boolean }>(`/api/me/history?${q}`, {
        cache: 'no-store',
        signal,
      });
      return {
        entries: after ? [...entries, ...r.history] : r.history,
        paused: r.paused,
        more: r.history.length === pageSize,
      };
    });
  }

  $effect(() => {
    load();
    return () => history.cancel();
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

  const keepOnly = (keep: (e: HistoryEntry) => boolean) =>
    history.update((h) => ({ ...h, entries: h.entries.filter(keep) }));

  const removeEntry = (e: HistoryEntry) =>
    action.perform(async () => {
      await send('DELETE', `/api/me/history/${e.id}`);
      keepOnly((x) => x.id !== e.id);
    });

  const removeDay = (start: number) =>
    action.perform(async () => {
      // Day boundaries are computed in local time, so a DST day still works.
      const next = new Date(start * 1000);
      next.setDate(next.getDate() + 1);
      const end = next.getTime() / 1000;
      await send('DELETE', `/api/me/history?from=${start}&to=${end}`);
      keepOnly((x) => x.viewed_at < start || x.viewed_at >= end);
    });

  function clearAll() {
    if (!confirm('Delete your whole history?')) return;
    action.perform(async () => {
      await send('DELETE', '/api/me/history');
      history.update((h) => ({ ...h, entries: [], more: false }));
    }, 'History cleared.');
  }

  const togglePause = () =>
    action.perform(async () => {
      const r = await send<{ paused: boolean }>('PUT', '/api/me/history/paused', { paused: !paused });
      history.update((h) => ({ ...h, paused: r.paused }));
      if (session.data) session.data.history_paused = r.paused;
    });
</script>

<div class="controls">
  <input type="search" placeholder="Filter" aria-label="Filter history" bind:value={filter} />
  <button class="secondary" onclick={togglePause} aria-pressed={paused} disabled={!history.data || action.pending}>
    {paused ? 'Resume history' : 'Pause history'}
  </button>
  {#if entries.length}<button class="secondary danger" onclick={clearAll} disabled={action.pending}>
      Clear all
    </button>{/if}
</div>
{#if paused}<p class="banner">History is paused: articles you read aren’t recorded.</p>{/if}

<RemoteContent remote={history} what="your history" retry={() => load(entries.at(-1))} paged>
  {#snippet children({ more })}
    {#each days as [start, list] (start)}
      <section>
        <h2>
          {dayLabel(start)}
          <button class="link danger small" onclick={() => removeDay(start)} disabled={action.pending}>
            Delete day
          </button>
        </h2>
        <ul class="items">
          {#each list as e (e.id)}
            <li>
              <span class="time">{formatTime(e.viewed_at)}</span>
              <a href={e.url}>{e.title}</a>
              <button
                class="link danger small"
                aria-label="Delete {e.title} from history"
                onclick={() => removeEntry(e)}
                disabled={action.pending}
              >
                ×
              </button>
            </li>
          {/each}
        </ul>
      </section>
    {:else}
      <p class="muted">{entries.length ? 'Nothing matches.' : 'No history.'}</p>
    {/each}
    {#if more}
      <button class="secondary" onclick={() => history.pending || load(entries.at(-1))} disabled={history.pending}>
        Older
      </button>
    {/if}
  {/snippet}
</RemoteContent>
<ActionStatus {action} />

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
