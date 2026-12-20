<script lang="ts">
  import { admin, saveSettings } from './state.svelte';

  // Each field is the saved value until edited; saving brings back the server's.
  let enabled = $derived(admin.settings?.mcp.enabled ?? false);
  let ratePerMin = $derived(admin.settings?.mcp.rate_per_min ?? 0);
  let concurrencyPerIP = $derived(admin.settings?.mcp.concurrency_per_ip ?? 0);
  let notice = $state('');

  async function save(event: SubmitEvent) {
    event.preventDefault();
    try {
      await saveSettings({ mcp: { enabled, rate_per_min: ratePerMin, concurrency_per_ip: concurrencyPerIP } });
      notice = 'MCP settings saved.';
    } catch (err) {
      notice = err instanceof Error ? err.message : String(err);
    }
  }
</script>

<p class="muted">
  <code>{location.origin}/mcp</code> lets AI tools search and read the library, anonymously and read-only. The MCP guide in
  docs/mcp.md shows how to connect clients.
</p>
{#if admin.settings}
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
    <div class="row"><button type="submit">Save</button></div>
    {#if notice}<p role="status">{notice}</p>{/if}
  </form>
{/if}

<style>
  .check {
    display: flex !important;
    align-items: center;
    gap: 0.5rem;
  }
</style>
