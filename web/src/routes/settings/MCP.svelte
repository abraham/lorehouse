<script lang="ts">
  import ActionStatus from '../../components/ActionStatus.svelte';
  import RemoteContent from '../../components/RemoteContent.svelte';
  import { Action } from '../../lib/remote.svelte';
  import { admin, loadSettings, saveSettings } from './state.svelte';

  // Each field is the saved value until edited; saving brings back the server's.
  let enabled = $derived(admin.settings.data?.mcp.enabled ?? false);
  let ratePerMin = $derived(admin.settings.data?.mcp.rate_per_min ?? 0);
  let concurrencyPerIP = $derived(admin.settings.data?.mcp.concurrency_per_ip ?? 0);
  const saving = new Action();

  function save(event: SubmitEvent) {
    event.preventDefault();
    saving.perform(
      () => saveSettings({ mcp: { enabled, rate_per_min: ratePerMin, concurrency_per_ip: concurrencyPerIP } }),
      'MCP settings saved.',
    );
  }
</script>

<p class="muted">
  <code>{location.origin}/mcp</code> lets AI tools search and read the library, anonymously and read-only. The MCP guide in
  docs/mcp.md shows how to connect clients.
</p>
<RemoteContent remote={admin.settings} what="the settings" retry={loadSettings}>
  <form class="form" onsubmit={save}>
    <label class="check"><input type="checkbox" bind:checked={enabled} /> Enabled</label>
    <label>
      Requests per minute, per IP
      <input type="number" min="1" max="100000" bind:value={ratePerMin} />
    </label>
    <label>
      Requests at once, per IP
      <input type="number" min="1" max="1000" bind:value={concurrencyPerIP} />
    </label>
    <div class="row"><button type="submit" disabled={saving.pending}>Save</button></div>
    <ActionStatus action={saving} pending="Saving…" />
  </form>
</RemoteContent>

<style>
  .check {
    display: flex !important;
    align-items: center;
    gap: 0.5rem;
  }
</style>
