<script lang="ts">
  // Admin settings land in a later milestone. For now: the updater, what the
  // server sees for this request, and signing everyone out.
  import { request } from '../lib/api';
  import { send } from '../lib/session.svelte';

  type MCP = { enabled: boolean; rate_per_min: number; concurrency_per_ip: number };
  let status = $state('');
  let mcp = $state<MCP | null>(null);
  let saving = $state(false);
  let whoami = $state('');
  let notice = $state('');

  async function get(url: string): Promise<string> {
    const res = await fetch(url, { cache: 'no-store' });
    const body = await res.json();
    if (res.status === 401 && body.step_up) location.assign(body.login_url);
    return JSON.stringify(body, null, 2);
  }

  $effect(() => {
    request<{ mcp: MCP }>('/api/admin/settings', { cache: 'no-store' })
      .then((s) => (mcp = s.mcp))
      .catch(() => {});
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

  async function saveMCP(event: SubmitEvent) {
    event.preventDefault();
    if (!mcp) return;
    saving = true;
    try {
      const s = await send<{ mcp: MCP }>('PUT', '/api/admin/settings', { mcp });
      mcp = s.mcp;
      notice = 'MCP settings saved.';
    } catch (err) {
      notice = err instanceof Error ? err.message : String(err);
    } finally {
      saving = false;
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
  <h2>MCP</h2>
  <p class="muted">
    The <code>/mcp</code> endpoint lets AI tools search and read your library, anonymously and read-only. See docs/mcp.md.
  </p>
  {#if mcp}
    <form class="mcp" onsubmit={saveMCP}>
      <label><input type="checkbox" bind:checked={mcp.enabled} /> Enabled</label>
      <label>Requests per minute, per IP <input type="number" min="1" max="100000" bind:value={mcp.rate_per_min} /></label>
      <label>Requests at once, per IP <input type="number" min="1" max="1000" bind:value={mcp.concurrency_per_ip} /></label>
      <button type="submit" disabled={saving}>Save</button>
    </form>
  {/if}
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

  .mcp {
    display: grid;
    gap: 0.6rem;
    justify-items: start;
  }

  .mcp input[type='number'] {
    width: 7rem;
    margin-left: 0.5rem;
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
