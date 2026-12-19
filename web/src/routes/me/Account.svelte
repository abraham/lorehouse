<script lang="ts">
  import { send, session, signOut } from '../../lib/session.svelte';
  import { prefs, savePrefs } from '../../lib/prefs.svelte';
  import type { Preferences } from '../../lib/types';
  import BookPicker from '../../components/BookPicker.svelte';

  let notice = $state('');
  let book = $state(prefs.default_book);

  $effect(() => {
    if (book !== prefs.default_book) savePrefs({ default_book: book });
  });

  async function revokeOthers() {
    try {
      const r = await send<{ revoked: number }>('POST', '/api/me/sessions/revoke-others');
      notice = `Signed out ${r.revoked} other ${r.revoked === 1 ? 'session' : 'sessions'}.`;
    } catch {
      notice = 'That didn’t work. Reload and try again.';
    }
  }

  async function deleteData() {
    if (!confirm('Delete your account and all your bookmarks, reading list, history and preferences? This can’t be undone.'))
      return;
    try {
      await send('DELETE', '/api/me');
      location.assign('/');
    } catch {
      notice = 'That didn’t work. Reload and try again.';
    }
  }
</script>

{#if session.me}
  <p>Signed in as <strong>{session.me.name || session.me.email}</strong>{session.me.email && session.me.name ? ` (${session.me.email})` : ''}.</p>
{/if}

<h2>Reading</h2>
<p class="muted">Synced to every device you sign in on.</p>
<div class="form">
  <label
    >Theme
    <select value={prefs.theme} onchange={(e) => savePrefs({ theme: (e.target as HTMLSelectElement).value as Preferences['theme'] })}>
      <option value="system">Same as the system</option>
      <option value="light">Light</option>
      <option value="dark">Dark</option>
    </select>
  </label>
  <label
    >Text size
    <input
      type="range"
      min="14"
      max="24"
      value={prefs.font_size}
      onchange={(e) => savePrefs({ font_size: Number((e.target as HTMLInputElement).value) })}
    />
    <span>{prefs.font_size}px</span>
  </label>
  <label
    >Page width
    <select value={prefs.width} onchange={(e) => savePrefs({ width: (e.target as HTMLSelectElement).value as Preferences['width'] })}>
      <option value="narrow">Narrow</option>
      <option value="normal">Normal</option>
      <option value="wide">Wide</option>
    </select>
  </label>
  <label>Default book <BookPicker bind:value={book} label="Default book" all="The largest installed" /></label>
</div>

<h2>Sessions</h2>
<div class="row">
  <button class="secondary" onclick={revokeOthers}>Sign out other devices</button>
  <button class="secondary" onclick={signOut}>Sign out</button>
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
