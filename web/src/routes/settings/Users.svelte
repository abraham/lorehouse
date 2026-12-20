<script lang="ts">
  import { send } from '../../lib/session.svelte';
  import { admin, saveSettings } from './state.svelte';

  let draft = $state<{ history_retention_days: number; inactive_user_days: number } | null>(null);
  let notice = $state('');

  $effect(() => {
    if (admin.settings && !draft) draft = { ...admin.settings.users };
  });

  async function save(event: SubmitEvent) {
    event.preventDefault();
    if (!draft) return;
    try {
      await saveSettings({ users: { ...draft } });
      notice = 'Saved.';
    } catch (err) {
      notice = err instanceof Error ? err.message : String(err);
    }
  }

  async function revokeAll() {
    if (!confirm('Sign out everyone, including you?')) return;
    try {
      await send('POST', '/api/admin/sessions/revoke-all');
      location.assign('/');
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

{#if draft}
  <section>
    <h2>Privacy</h2>
    <form class="form" onsubmit={save}>
      <label
        >Keep history for (days)
        <input type="number" min="0" bind:value={draft.history_retention_days} />
        <span class="hint">0 keeps it forever. Users can also pause or clear their own history.</span>
      </label>
      <label
        >Delete users inactive for (days)
        <input type="number" min="0" bind:value={draft.inactive_user_days} />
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
