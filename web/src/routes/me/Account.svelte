<script lang="ts">
  import { page } from '../../lib/location';
  import { send, session, signOut } from '../../lib/session.svelte';
  import { prefs, prefsSync, savePrefs } from '../../lib/prefs.svelte';
  import type { Preferences } from '../../lib/types';
  import CollectionPicker from '../../components/CollectionPicker.svelte';

  let notice = $state('');

  async function revokeOthers() {
    try {
      const r = await send<{ revoked: number }>('POST', '/api/me/sessions/revoke-others');
      notice = `Signed out ${r.revoked} other ${r.revoked === 1 ? 'session' : 'sessions'}.`;
    } catch {
      notice = 'That didn’t work. Reload and try again.';
    }
  }

  async function onSignOut() {
    if (!(await signOut())) notice = 'Couldn’t sign out. Reload the page and try again.';
  }

  async function deleteData() {
    if (
      !confirm(
        'Delete your account and all your bookmarks, reading list, history and preferences? This can’t be undone.',
      )
    )
      return;
    try {
      await send('DELETE', '/api/me');
      page.assign('/');
    } catch {
      notice = 'That didn’t work. Reload and try again.';
    }
  }
</script>

{#if session.me}
  <p>
    Signed in as <strong>{session.me.name || session.me.email}</strong>{session.me.email && session.me.name
      ? ` (${session.me.email})`
      : ''}.
  </p>
{/if}

<h2>Reading</h2>
<p class="muted">Synced to every device you sign in on.</p>
{#if prefsSync.error}
  <p class="error" role="alert">Saved on this device only; syncing failed: {prefsSync.error}</p>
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

<h2>Sessions</h2>
<div class="row">
  <button class="secondary" onclick={revokeOthers}>Sign out other devices</button>
  <button class="secondary" onclick={onSignOut}>Sign out</button>
</div>

<h2>Your data</h2>
<p class="muted">Deletes your account here with everything in it. Signing in again starts afresh.</p>
<button class="secondary danger" onclick={deleteData}>Delete my data</button>
{#if notice}<p role="status">{notice}</p>{/if}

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
