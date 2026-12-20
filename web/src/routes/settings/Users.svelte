<script lang="ts">
  import { page } from '../../lib/location';
  import { send } from '../../lib/session.svelte';
  import { admin, saveSettings } from './state.svelte';

  // Each field is the saved value until edited; saving brings back the server's.
  let historyDays = $derived(admin.settings?.users.history_retention_days ?? 0);
  let inactiveDays = $derived(admin.settings?.users.inactive_user_days ?? 0);
  let notice = $state('');

  async function save(event: SubmitEvent) {
    event.preventDefault();
    try {
      await saveSettings({ users: { history_retention_days: historyDays, inactive_user_days: inactiveDays } });
      notice = 'Saved.';
    } catch (err) {
      notice = err instanceof Error ? err.message : String(err);
    }
  }

  async function revokeAll() {
    if (!confirm('Sign out everyone, including you?')) return;
    try {
      await send('POST', '/api/admin/sessions/revoke-all');
      page.assign('/');
    } catch (err) {
      notice = err instanceof Error ? err.message : String(err);
    }
  }
</script>

{#if admin.status}
  <section class="card">
    <h2>Totals</h2>
    <p>
      {admin.status.users.users} users · {admin.status.users.bookmarks} bookmarks and reading-list entries ·
      {admin.status.users.history} history entries
    </p>
    <p class="muted">Admins see only these totals, never anyone’s bookmarks or history.</p>
  </section>
{/if}

{#if admin.settings}
  <section>
    <h2>Privacy</h2>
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
      <div class="row"><button type="submit">Save</button></div>
    </form>
  </section>
{/if}

<section>
  <h2>Sessions</h2>
  <button class="secondary danger" onclick={revokeAll}>Sign out everyone</button>
</section>
{#if notice}<p role="status">{notice}</p>{/if}
