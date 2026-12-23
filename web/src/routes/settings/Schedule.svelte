<script lang="ts">
  import { admin, saveSettings } from './state.svelte';

  // Each field is the saved value until edited; saving brings back the server's.
  let schedule = $derived(admin.settings?.schedule ?? '');
  let catalog = $derived(admin.settings?.catalog ?? '');
  let minFreeGB = $derived(admin.settings?.min_free_gb ?? 0);
  let bandwidthMbps = $derived(admin.settings?.bandwidth_limit_mbps ?? 0);
  let quietHours = $derived(admin.settings?.quiet_hours ?? '');
  let notice = $state('');

  async function save(event: SubmitEvent) {
    event.preventDefault();
    try {
      await saveSettings({
        schedule,
        catalog,
        min_free_gb: minFreeGB,
        bandwidth_limit_mbps: bandwidthMbps,
        quiet_hours: quietHours,
      });
      notice = 'Saved.';
    } catch (err) {
      notice = err instanceof Error ? err.message : String(err);
    }
  }
</script>

{#if admin.settings}
  <form class="form" onsubmit={save}>
    <label>
      Update schedule
      <input bind:value={schedule} required />
      <span class="hint">Cron, in the container’s time zone (TZ). 0 4 * * * is every day at 04:00.</span>
    </label>
    <label>
      Minimum free space (GB)
      <input type="number" min="0" step="1" bind:value={minFreeGB} />
      <span class="hint">A download only starts if this much space would be left after it.</span>
    </label>
    <label>
      Bandwidth limit (Mbit/s)
      <input type="number" min="0" step="1" bind:value={bandwidthMbps} />
      <span class="hint">0 for no limit. Applies at once and is shared by all active downloads.</span>
    </label>
    <label>
      Quiet hours
      <input bind:value={quietHours} placeholder="08:00-23:00" />
      <span class="hint">Downloads pause in this daily window. Empty for none.</span>
    </label>
    <label>
      Catalog
      <input type="url" bind:value={catalog} required />
      <span class="hint">The Kiwix OPDS feed new versions come from.</span>
    </label>
    <div class="row"><button type="submit">Save</button></div>
    {#if notice}<p role="status">{notice}</p>{/if}
  </form>
{/if}
