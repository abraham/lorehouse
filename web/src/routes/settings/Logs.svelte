<script lang="ts">
  import RemoteContent from '../../components/RemoteContent.svelte';
  import { Remote } from '../../lib/remote.svelte';
  import { admin, adminRequest, loadLogs, when } from './state.svelte';

  type Entry = { at: string; user: string; action: string; detail: Record<string, unknown>; ip: string };
  let level = $state('INFO');
  const audit = new Remote<Entry[]>();
  const whoami = new Remote<string>();

  const loadAudit = () =>
    audit.run(
      async (signal) => (await adminRequest<{ entries: Entry[] }>('/api/admin/audit?limit=100', { signal })).entries,
    );
  const loadWhoami = () =>
    whoami.run(async (signal) => JSON.stringify(await adminRequest('/api/admin/whoami', { signal }), null, 2));

  $effect(() => {
    loadLogs();
    loadWhoami();
    return () => {
      admin.logs.cancel();
      whoami.cancel();
      audit.cancel();
    };
  });

  $effect(() => {
    void admin.auditVersion;
    loadAudit();
  });

  const rank: Record<string, number> = { DEBUG: 0, INFO: 1, WARN: 2, ERROR: 3 };
  const shown = $derived((admin.logs.data ?? []).filter((r) => (rank[r.level] ?? 1) >= rank[level]).toReversed());

  function attrs(a: Record<string, unknown> | undefined): string {
    return Object.entries(a ?? {})
      .map(([k, v]) => `${k}=${typeof v === 'string' ? v : JSON.stringify(v)}`)
      .join(' ');
  }
</script>

<section>
  <div class="row head">
    <h2>Logs</h2>
    <select aria-label="Level" bind:value={level}>
      <option value="INFO">Info and above</option>
      <option value="WARN">Warnings and errors</option>
      <option value="ERROR">Errors</option>
    </select>
  </div>
  <RemoteContent remote={admin.logs} what="the logs" retry={loadLogs}>
    <!-- Not a live region: a busy server would read out line after line. It
       scrolls, so it takes focus for keyboard users. -->
    <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
    <div class="log card" role="region" aria-label="Log lines" tabindex="0">
      {#each shown as r (r)}
        <div class="line {r.level.toLowerCase()}">
          <span class="time">{when(r.time)}</span>
          <span class="level">{r.level}</span>
          <span>{r.msg}</span>
          <span class="muted">{attrs(r.attrs)}</span>
        </div>
      {:else}
        <p class="muted">No log lines yet.</p>
      {/each}
    </div>
  </RemoteContent>
</section>

<section>
  <h2>Audit trail</h2>
  <RemoteContent remote={audit} what="the audit trail" retry={loadAudit}>
    {#snippet children(entries)}
      <table>
        <thead><tr><th>When</th><th>Who</th><th>Action</th><th>Details</th><th>IP</th></tr></thead>
        <tbody>
          {#each entries as a, i (i)}
            <tr>
              <td>{when(a.at)}</td>
              <td>{a.user || '–'}</td>
              <td>{a.action}</td>
              <td class="muted">{attrs(a.detail)}</td>
              <td class="muted">{a.ip}</td>
            </tr>
          {:else}
            <tr><td colspan="5" class="muted">No admin actions yet.</td></tr>
          {/each}
        </tbody>
      </table>
    {/snippet}
  </RemoteContent>
</section>

<section>
  <h2>Your request</h2>
  <p class="muted">What the server sees: useful for checking TRUSTED_PROXIES and the groups claim.</p>
  <RemoteContent remote={whoami} what="it" retry={loadWhoami}>
    {#snippet children(json)}<pre class="card">{json}</pre>{/snippet}
  </RemoteContent>
</section>

<style>
  .head {
    justify-content: space-between;
  }

  .log {
    max-height: 26rem;
    overflow: auto;
    font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
    font-size: 0.8rem;
  }

  .line {
    display: flex;
    gap: 0.6rem;
    padding: 0.15rem 0;
    flex-wrap: wrap;
  }

  .time {
    color: var(--muted);
  }

  .level {
    width: 3.2rem;
  }

  .warn .level {
    color: #b26a00;
  }

  .error .level {
    color: var(--danger);
  }

  pre {
    overflow-x: auto;
    font-size: 0.8rem;
  }
</style>
