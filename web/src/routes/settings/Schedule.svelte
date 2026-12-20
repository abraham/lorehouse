<script lang="ts">
  import { admin, saveSettings } from './state.svelte';

  let draft = $state<{ schedule: string; catalog: string; min_free_gb: number; bandwidth_limit_mbps: number; quiet_hours: string } | null>(null);
  let notice = $state('');

  $effect(() => {
    const s = admin.settings;
    if (s && !draft) {
      draft = { schedule: s.schedule, catalog: s.catalog, min_free_gb: s.min_free_gb, bandwidth_limit_mbps: s.bandwidth_limit_mbps, quiet_hours: s.quiet_hours };
    }
  });

  async function save(event: SubmitEvent) {
    event.preventDefault();
    if (!draft) return;
    try {
      await saveSettings({ ...draft });
      notice = 'Saved.';
    } catch (err) {
      notice = err instanceof Error ? err.message : String(err);
    }
  }
</script>

{#if draft}
  <form class="form" onsubmit={save}>
    <label
      >Update schedule
      <input bind:value={draft.schedule} required />
      <span class="hint">Cron, in the container’s time zone (TZ). 0 4 * * * is every day at 04:00.</span>
    </label>
    <label
      >Minimum free space (GB)
      <input type="number" min="0" step="1" bind:value={draft.min_free_gb} />
      <span class="hint">A download only starts if this much space would be left after it.</span>
    </label>
    <label
      >Bandwidth limit (Mbit/s)
      <input type="number" min="0" step="1" bind:value={draft.bandwidth_limit_mbps} />
      <span class="hint">0 for no limit. Applies at once, also to a download in progress.</span>
    </label>
    <label
      >Quiet hours
      <input bind:value={draft.quiet_hours} placeholder="08:00-23:00" />
      <span class="hint">Downloads pause in this daily window. Empty for none.</span>
    </label>
    <label
      >Catalog
      <input type="url" bind:value={draft.catalog} required />
      <span class="hint">The Kiwix OPDS feed new versions come from.</span>
    </label>
    <div class="row"><button type="submit">Save</button></div>
    {#if notice}<p role="status">{notice}</p>{/if}
  </form>
{/if}
