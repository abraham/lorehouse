<script lang="ts">
  import ActionStatus from '../../components/ActionStatus.svelte';
  import RemoteContent from '../../components/RemoteContent.svelte';
  import { Action, Remote } from '../../lib/remote.svelte';
  import { send } from '../../lib/session.svelte';
  import { admin, loadSettings, saveSettings } from './state.svelte';

  // Each field is the saved value until edited; saving brings back the server's.
  let ntfy = $derived(admin.settings.data?.notify.ntfy ?? '');
  let webhook = $derived(admin.settings.data?.notify.webhook ?? '');
  let healthchecks = $derived(admin.settings.data?.notify.healthchecks ?? '');
  const saving = new Action();
  const testing = new Remote<Record<string, string>>();

  function save(event: SubmitEvent) {
    event.preventDefault();
    saving.perform(() => saveSettings({ notify: { ntfy, webhook, healthchecks } }), 'Saved.');
  }

  const test = () =>
    testing.run(
      async () => (await send<{ results: Record<string, string> }>('POST', '/api/admin/notify/test')).results,
      { keep: 'never' },
    );
</script>

<RemoteContent remote={admin.settings} what="the settings" retry={loadSettings}>
  <form class="form" onsubmit={save}>
    <p class="muted">
      Lorehouse tells you when a new version is installed, a pack is skipped for lack of space, or an update fails.
    </p>
    <label>
      ntfy topic URL
      <input type="url" bind:value={ntfy} placeholder="https://ntfy.sh/my-lorehouse" />
    </label>
    <label>
      Webhook URL
      <input type="url" bind:value={webhook} placeholder="https://example.com/hooks/lorehouse" />
      <span class="hint">Receives a JSON POST: event, title, message and time.</span>
    </label>
    <label>
      Healthchecks.io ping URL
      <input type="url" bind:value={healthchecks} placeholder="https://hc-ping.com/…" />
      <span class="hint">Pinged after every update; /fail when one fails.</span>
    </label>
    <div class="row">
      <button type="submit" disabled={saving.pending}>Save</button>
      <button type="button" class="secondary" onclick={test} disabled={testing.pending}>Send a test</button>
    </div>
    <ActionStatus action={saving} pending="Saving…" />
    {#if testing.pending}
      <p class="muted" role="status">Sending a test…</p>
    {:else if testing.error}
      <p class="error" role="alert">Couldn’t send a test: {testing.error.message}</p>
    {:else if testing.data}
      {#if Object.keys(testing.data).length === 0}
        <p class="muted">Nothing is configured yet. Save first, then test.</p>
      {:else}
        <ul>
          {#each Object.entries(testing.data) as [channel, result] (channel)}
            <li>{channel}: <span class={['badge', { good: result === 'ok', bad: result !== 'ok' }]}>{result}</span></li>
          {/each}
        </ul>
      {/if}
    {/if}
  </form>
</RemoteContent>
