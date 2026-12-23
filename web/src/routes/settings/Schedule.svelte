<script lang="ts">
  import ActionStatus from '../../components/ActionStatus.svelte';
  import RemoteContent from '../../components/RemoteContent.svelte';
  import { Action } from '../../lib/remote.svelte';
  import { admin, loadSettings, saveSettings } from './state.svelte';

  // Each field is the saved value until edited; saving brings back the server's.
  let schedule = $derived(admin.settings.data?.schedule ?? '');
  let catalog = $derived(admin.settings.data?.catalog ?? '');
  let minFreeGB = $derived(admin.settings.data?.min_free_gb ?? 0);
  let bandwidthMbps = $derived(admin.settings.data?.bandwidth_limit_mbps ?? 0);
  let quietHours = $derived(admin.settings.data?.quiet_hours ?? '');
  const saving = new Action();

  function save(event: SubmitEvent) {
    event.preventDefault();
    saving.perform(
      () =>
        saveSettings({
          schedule,
          catalog,
          min_free_gb: minFreeGB,
          bandwidth_limit_mbps: bandwidthMbps,
          quiet_hours: quietHours,
        }),
      'Saved.',
    );
  }
</script>

<RemoteContent remote={admin.settings} what="the settings" retry={loadSettings}>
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
    <div class="row"><button type="submit" disabled={saving.pending}>Save</button></div>
    <ActionStatus action={saving} pending="Saving…" />
  </form>
</RemoteContent>
