<script lang="ts">
  import ActionStatus from '../../components/ActionStatus.svelte';
  import RemoteContent from '../../components/RemoteContent.svelte';
  import { Action } from '../../lib/remote.svelte';
  import { page } from '../../lib/location';
  import { send } from '../../lib/session.svelte';
  import { admin, loadSettings, loadStatus, saveSettings } from './state.svelte';

  // Each field is the saved value until edited; saving brings back the server's.
  let historyDays = $derived(admin.settings.data?.users.history_retention_days ?? 0);
  let inactiveDays = $derived(admin.settings.data?.users.inactive_user_days ?? 0);
  const saving = new Action();
  const revoking = new Action();

  function save(event: SubmitEvent) {
    event.preventDefault();
    saving.perform(
      () => saveSettings({ users: { history_retention_days: historyDays, inactive_user_days: inactiveDays } }),
      'Saved.',
    );
  }

  async function revokeAll() {
    if (!confirm('Sign out everyone, including you?')) return;
    if (await revoking.perform(() => send('POST', '/api/admin/sessions/revoke-all'), 'Everyone is signed out.'))
      page.assign('/');
  }
</script>

<section class="card">
  <h2>Totals</h2>
  <RemoteContent remote={admin.status} what="the totals" retry={loadStatus}>
    {#snippet children({ users })}
      <p>
        {users.users} users · {users.bookmarks} bookmarks and reading-list entries · {users.history} history entries
      </p>
    {/snippet}
  </RemoteContent>
  <p class="muted">Admins see only these totals, never anyone’s bookmarks or history.</p>
</section>

<section>
  <h2>Privacy</h2>
  <RemoteContent remote={admin.settings} what="the settings" retry={loadSettings}>
    <form class="form" onsubmit={save}>
      <label>
        Keep history for (days)
        <input type="number" min="0" bind:value={historyDays} />
        <span class="hint">0 keeps it forever. Users can also pause or clear their own history.</span>
      </label>
      <label>
        Delete users inactive for (days)
        <input type="number" min="0" bind:value={inactiveDays} />
        <span class="hint">Users who haven’t signed in for this long are deleted with their data. 0 never.</span>
      </label>
      <div class="row"><button type="submit" disabled={saving.pending}>Save</button></div>
      <ActionStatus action={saving} pending="Saving…" />
    </form>
  </RemoteContent>
</section>

<section>
  <h2>Sessions</h2>
  <button class="secondary danger" onclick={revokeAll} disabled={revoking.pending}>Sign out everyone</button>
</section>
<ActionStatus action={revoking} />
