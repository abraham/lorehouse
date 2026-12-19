<script lang="ts">
  // Admin settings land in a later milestone. For now: the updater, what the
  // server sees for this request, and signing everyone out.
  import { send } from '../lib/session.svelte';

  let status = $state('');
  let whoami = $state('');
  let notice = $state('');

  async function get(url: string): Promise<string> {
    const res = await fetch(url, { cache: 'no-store' });
    const body = await res.json();
    if (res.status === 401 && body.step_up) location.assign(body.login_url);
    return JSON.stringify(body, null, 2);
  }

  $effect(() => {
    get('/api/admin/status').then((s) => (status = s));
    get('/api/admin/whoami').then((s) => (whoami = s));
  });

  async function update() {
    try {
      await send('POST', '/api/admin/update');
      notice = 'Update started.';
      status = await get('/api/admin/status');
    } catch (err) {
      notice = err instanceof Error ? err.message : String(err);
    }
  }

  async function revokeAll() {
    try {
      await send('POST', '/api/admin/sessions/revoke-all');
      location.assign('/');
    } catch {
      notice = 'That didn’t work. Reload and try again.';
    }
  }

</script>

<svelte:head><title>Settings – Lorehouse</title></svelte:head>

<div class="page">
  <h1>Settings</h1>
  <p class="muted">The full settings screens are on the way.</p>
  <h2>Updates</h2>
  <button onclick={update}>Update now</button>
  <pre>{status || 'Loading…'}</pre>
  <h2>Your request</h2>
  <pre>{whoami || 'Loading…'}</pre>
  <h2>Sessions</h2>
  <button class="secondary danger" onclick={revokeAll}>Sign out all sessions</button>
  {#if notice}<p role="status">{notice}</p>{/if}
</div>

<style>
  .page {
    max-width: 46rem;
    margin: 2rem auto 4rem;
    padding: 0 1.25rem;
  }

  pre {
    overflow-x: auto;
    font-size: 0.8rem;
    padding: 1rem;
    border-radius: 0.6rem;
    background: var(--card);
    border: 1px solid var(--border);
  }
</style>
