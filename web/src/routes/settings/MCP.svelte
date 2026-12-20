<script lang="ts">
  import { admin, saveSettings } from './state.svelte';

  let draft = $state<{ enabled: boolean; rate_per_min: number; concurrency_per_ip: number } | null>(null);
  let notice = $state('');

  $effect(() => {
    if (admin.settings && !draft) draft = { ...admin.settings.mcp };
  });

  async function save(event: SubmitEvent) {
    event.preventDefault();
    if (!draft) return;
    try {
      await saveSettings({ mcp: { ...draft } });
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
{#if draft}
  <form class="form" onsubmit={save}>
    <label class="check"><input type="checkbox" bind:checked={draft.enabled} /> Enabled</label>
    <label
      >Requests per minute, per IP
      <input type="number" min="1" max="100000" bind:value={draft.rate_per_min} />
    </label>
    <label
      >Requests at once, per IP
      <input type="number" min="1" max="1000" bind:value={draft.concurrency_per_ip} />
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
