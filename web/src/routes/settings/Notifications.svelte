<script lang="ts">
  import { send } from '../../lib/session.svelte';
  import { admin, saveSettings } from './state.svelte';

  let draft = $state<{ ntfy: string; webhook: string; healthchecks: string } | null>(null);
  let notice = $state('');
  let results = $state<Record<string, string> | null>(null);

  $effect(() => {
    if (admin.settings && !draft) draft = { ...admin.settings.notify };
  });

  async function save(event: SubmitEvent) {
    event.preventDefault();
    if (!draft) return;
    try {
      await saveSettings({ notify: { ...draft } });
      notice = 'Saved.';
    } catch (err) {
      notice = err instanceof Error ? err.message : String(err);
    }
  }

  async function test() {
    results = null;
    try {
      results = (await send<{ results: Record<string, string> }>('POST', '/api/admin/notify/test')).results;
    } catch (err) {
      notice = err instanceof Error ? err.message : String(err);
    }
  }
</script>

{#if draft}
  <form class="form" onsubmit={save}>
    <p class="muted">Lorehouse tells you when a new version is installed, a pack is skipped for lack of space, or an update fails.</p>
    <label
      >ntfy topic URL
      <input type="url" bind:value={draft.ntfy} placeholder="https://ntfy.sh/my-lorehouse" />
    </label>
    <label
      >Webhook URL
      <input type="url" bind:value={draft.webhook} placeholder="https://example.com/hooks/lorehouse" />
      <span class="hint">Receives a JSON POST: event, title, message and time.</span>
    </label>
    <label
      >Healthchecks.io ping URL
      <input type="url" bind:value={draft.healthchecks} placeholder="https://hc-ping.com/…" />
      <span class="hint">Pinged after every update; /fail when one fails.</span>
    </label>
    <div class="row">
      <button type="submit">Save</button>
      <button type="button" class="secondary" onclick={test}>Send a test</button>
    </div>
    {#if notice}<p role="status">{notice}</p>{/if}
    {#if results}
      {#if Object.keys(results).length === 0}
        <p class="muted">Nothing is configured yet. Save first, then test.</p>
      {:else}
        <ul>
          {#each Object.entries(results) as [channel, result] (channel)}
            <li>{channel}: <span class={['badge', { good: result === 'ok', bad: result !== 'ok' }]}>{result}</span></li>
          {/each}
        </ul>
      {/if}
    {/if}
  </form>
{/if}
