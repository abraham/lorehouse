<script lang="ts">
  import { page } from '../../lib/location';
  import { send, session, signOut } from '../../lib/session.svelte';
  import { loadServerPrefs, prefs, prefsLoad, prefsSync, savePrefs } from '../../lib/prefs.svelte';
  import { Action } from '../../lib/remote.svelte';
  import type { Preferences } from '../../lib/types';
  import ActionStatus from '../../components/ActionStatus.svelte';
  import CollectionPicker from '../../components/CollectionPicker.svelte';

  const action = new Action();

  const revokeOthers = () =>
    action.perform(
      () => send<{ revoked: number }>('POST', '/api/me/sessions/revoke-others'),
      ({ revoked }) => `Signed out ${revoked} other ${revoked === 1 ? 'session' : 'sessions'}.`,
    );

  async function deleteData() {
    if (
      !confirm(
        'Delete your account and all your bookmarks, reading list, history and preferences? This can’t be undone.',
      )
    )
      return;
    if (await action.perform(() => send('DELETE', '/api/me'), 'Your data is deleted.')) page.assign('/');
  }
</script>

{#if session.data}
  {const { name, email } = $derived(session.data)}
  <p>
    Signed in as <strong>{name || email}</strong>{email && name ? ` (${email})` : ''}.
  </p>
{/if}

<h2>Reading</h2>
<p class="muted">Synced to every device you sign in on.</p>
{#if prefsLoad.error}
  <p class="error" role="alert">
    Showing this device’s preferences; couldn’t load the synced ones: {prefsLoad.error.message}
    <button class="link" onclick={loadServerPrefs}>Try again</button>
  </p>
{/if}
<div class="form">
  <label>
    Theme
    <select bind:value={() => prefs.theme, (theme: Preferences['theme']) => savePrefs({ theme })}>
      <option value="system">Same as the system</option>
      <option value="light">Light</option>
      <option value="dark">Dark</option>
    </select>
  </label>
  <label>
    Text size
    <input
      type="range"
      min="14"
      max="24"
      value={prefs.font_size}
      onchange={(e) => savePrefs({ font_size: e.currentTarget.valueAsNumber })}
    />
    <span>{prefs.font_size}px</span>
  </label>
  <label>
    Page width
    <select bind:value={() => prefs.width, (width: Preferences['width']) => savePrefs({ width })}>
      <option value="narrow">Narrow</option>
      <option value="normal">Normal</option>
      <option value="wide">Wide</option>
    </select>
  </label>
  <!-- The picker is its own label: labels can't be nested. -->
  <CollectionPicker
    bind:value={() => prefs.default_collection, (collection) => savePrefs({ default_collection: collection })}
    label="Default collection"
    all="The largest installed"
    showLabel
  />
</div>
{#if prefsSync.pending}
  <p class="muted" role="status">Saving…</p>
{:else if prefsSync.error}
  <p class="error" role="alert">
    Saved on this device only; syncing failed: {prefsSync.error.message}
    <button class="link" onclick={() => savePrefs({})}>Try again</button>
  </p>
{:else if prefsSync.data}
  <p class="muted" role="status">Saved.</p>
{/if}

<h2>Sessions</h2>
<div class="row">
  <button class="secondary" onclick={revokeOthers} disabled={action.pending}>Sign out other devices</button>
  <button class="secondary" onclick={() => action.perform(signOut)} disabled={action.pending}>Sign out</button>
</div>

<h2>Your data</h2>
<p class="muted">Deletes your account here with everything in it. Signing in again starts afresh.</p>
<button class="secondary danger" onclick={deleteData} disabled={action.pending}>Delete my data</button>
<ActionStatus {action} />

<style>
  h2 {
    font-size: 1.1rem;
    margin: 2rem 0 0.4rem;
  }

  .form {
    display: grid;
    gap: 0.8rem;
  }

  .form label {
    display: flex;
    align-items: center;
    gap: 0.8rem;
    flex-wrap: wrap;
  }

  .row {
    display: flex;
    gap: 0.6rem;
    flex-wrap: wrap;
  }
</style>
