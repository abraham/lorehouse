<script lang="ts">
  import { send } from '../../lib/session.svelte';
  import { admin, bytes, duration, loadStatus, when } from './state.svelte';

  let notice = $state('');

  async function act(fn: () => Promise<unknown>, done: string) {
    notice = '';
    try {
      await fn();
      notice = done;
      await loadStatus();
    } catch (err) {
      notice = err instanceof Error ? err.message : String(err);
    }
  }

  const u = $derived(admin.status?.updater);
  const disk = $derived(admin.status?.disk);
  const used = $derived(
    disk?.total_bytes && disk.free_bytes !== undefined ? 1 - disk.free_bytes / disk.total_bytes : 0,
  );
  const packs = $derived(new Set(admin.status?.collections.map((b) => b.name + b.flavour)).size);
  const runs = $derived(admin.status?.runs ?? []);
  const lastRun = $derived(runs.find((r) => r.status !== 'running'));
  const file = $derived(encodeURIComponent(u?.file ?? ''));
</script>

{#if admin.status}
  <section>
    <div class="card">
      <div class="row head">
        <h2>Updates</h2>
        {#if u?.running}
          <span class="badge good">Running{u.trigger ? ` (${u.trigger})` : ''}</span>
        {:else}
          <button onclick={() => act(() => send('POST', '/api/admin/update'), 'Update started.')}>Update now</button>
        {/if}
      </div>
      {#if u?.running}
        <p>
          {u.pack ?? ''}
          {#if u.phase}· <strong>{u.paused ? 'paused' : u.phase}</strong>{/if}
          {#if u.file}· {u.file}{/if}
        </p>
        {#if u.phase === 'download' && u.total}
          <progress max={u.total} value={u.done ?? 0} aria-label="Download progress"></progress>
          <p class="muted">
            {bytes(u.done)} of {bytes(u.total)}
            {#if !u.paused && u.bytes_per_sec}· {bytes(u.bytes_per_sec)}/s · {duration(u.eta_seconds)} left{/if}
          </p>
          <div class="row">
            {#if u.paused}
              <button
                class="secondary"
                onclick={() => act(() => send('POST', `/api/admin/downloads/${file}/resume`), 'Resumed.')}
              >
                Resume
              </button>
            {:else}
              <button
                class="secondary"
                onclick={() => act(() => send('POST', `/api/admin/downloads/${file}/pause`), 'Paused.')}
              >
                Pause
              </button>
            {/if}
            <button
              class="secondary danger"
              onclick={() =>
                confirm('Cancel this download and delete what has been downloaded?') &&
                act(() => send('POST', `/api/admin/downloads/${file}/cancel`), 'Cancelled.')}
            >
              Cancel download
            </button>
          </div>
        {/if}
      {/if}
      <p class="muted">
        {#if lastRun}Last run {when(lastRun.finished_at ?? lastRun.started_at)}: <strong>{lastRun.status}</strong>.{/if}
        {#if u?.next_run}Next run {when(u.next_run)}.{/if}
      </p>
      {#if lastRun?.error}<p class="error">{lastRun.error}</p>{/if}
      {#if notice}<p role="status">{notice}</p>{/if}
    </div>
  </section>

  <section class="grid">
    <div class="card">
      <h2>Disk</h2>
      {#if disk?.total_bytes}
        <progress max="1" value={used} aria-label="Disk space used"></progress>
        <p class="muted">{bytes(disk.free_bytes)} free of {bytes(disk.total_bytes)}</p>
      {/if}
    </div>
    <div class="card">
      <h2>Library</h2>
      <p>
        {packs}
        {packs === 1 ? 'pack' : 'packs'}, {admin.status.collections.length}
        {admin.status.collections.length === 1 ? 'version' : 'versions'}
      </p>
      <a href="/settings/library">Manage versions</a> · <a href="/settings/packs">Add packs</a>
    </div>
    <div class="card">
      <h2>Users</h2>
      <p>
        {admin.status.users.users} users, {admin.status.users.bookmarks} bookmarks, {admin.status.users.history} history entries
      </p>
      <p class="muted">Only totals are shown; no one’s lists are visible here.</p>
    </div>
  </section>

  <section>
    <h2>Recent runs</h2>
    {#if runs.length === 0}
      <p class="muted">No runs yet.</p>
    {:else}
      <table>
        <thead><tr><th>Started</th><th>Trigger</th><th>Result</th><th>Packs</th></tr></thead>
        <tbody>
          {#each runs as r (r.id)}
            <tr>
              <td>{when(r.started_at)}</td>
              <td>{r.trigger}</td>
              <td>
                <span class={['badge', { good: r.status === 'ok', bad: r.status === 'failed' }]}>{r.status}</span>
              </td>
              <td>
                {#each r.detail?.packs ?? [] as p, i (i)}
                  <div>
                    {p.pack}: {p.outcome}{p.error ? ` – ${p.error}` : ''}{p.pruned?.length
                      ? ` (pruned ${p.pruned.join(', ')})`
                      : ''}
                  </div>
                {/each}
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    {/if}
  </section>
{:else if !admin.error}
  <p class="muted">Loading…</p>
{/if}

<style>
  .head {
    justify-content: space-between;
  }

  .head h2 {
    margin: 0;
  }
</style>
