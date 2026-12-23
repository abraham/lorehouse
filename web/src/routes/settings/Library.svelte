<script lang="ts">
  import ActionStatus from '../../components/ActionStatus.svelte';
  import RemoteContent from '../../components/RemoteContent.svelte';
  import { Action } from '../../lib/remote.svelte';
  import { send } from '../../lib/session.svelte';
  import { admin, bytes, loadSettings, loadStatus, saveSettings, type AdminCollection } from './state.svelte';

  const action = new Action();
  // The saved value until edited; a save brings back the server's.
  let keep = $derived(admin.settings.data?.keep ?? 0);

  // Versions grouped by pack, newest first (the server sorts them).
  const groups = $derived.by(() => {
    const out = new Map<string, AdminCollection[]>();
    for (const b of admin.status.data?.collections ?? []) {
      const key = `${b.name} ${b.flavour}`;
      out.set(key, [...(out.get(key) ?? []), b]);
    }
    return [...out.values()];
  });

  async function act(fn: () => Promise<unknown>, done: string) {
    if (await action.perform(fn, done)) await loadStatus();
  }

  // The server refuses to delete during an update, so don't ask to confirm it.
  async function remove(b: AdminCollection) {
    if (admin.status.data?.updater?.running) {
      action.fail(new Error(`Can’t delete ${b.file} while an update is running. Try again when it’s done.`));
      return;
    }
    if (!confirm(`Delete ${b.file}? Bookmarks to it open the newest version instead.`)) return;
    await act(() => send('DELETE', `/api/admin/versions/${path(b)}`), `Deleted ${b.file}.`);
  }

  const path = (b: AdminCollection) => encodeURIComponent(b.file);

  function index(b: AdminCollection): string {
    if (admin.index.collection === b.collection) return `building ${Math.round(admin.index.progress * 100)}%`;
    return b.index;
  }

  async function saveKeep(event: SubmitEvent) {
    event.preventDefault();
    await act(
      () => saveSettings({ keep }),
      `Keeping ${keep} ${keep === 1 ? 'version' : 'versions'} per pack from the next update.`,
    );
  }
</script>

<section>
  <h2>Retention</h2>
  <RemoteContent remote={admin.settings} what="the settings" retry={loadSettings}>
    <form class="row" onsubmit={saveKeep}>
      <label>Versions to keep per pack <input type="number" min="1" max="100" bind:value={keep} class="keep" /></label>
      <button type="submit" disabled={action.pending}>Save</button>
    </form>
  </RemoteContent>
  <p class="muted">
    Older versions are deleted once the newest is installed; pinned ones are always kept. A download needs room for one
    more version.
  </p>
</section>

<RemoteContent remote={admin.status} what="the library" retry={loadStatus}>
  {#each groups as versions (versions[0].name + versions[0].flavour)}
    <section class="card">
      <h2>
        {versions[0].title}
        <span class="badge">{versions[0].language}</span>
        {#if versions[0].flavour}<span class="badge">{versions[0].flavour}</span>{/if}
        {#if versions[0].configured}<span class="badge good">updated automatically</span>{/if}
      </h2>
      <table>
        <thead>
          <tr>
            <th>Version</th><th>Size</th><th>Articles</th><th>Title index</th><th>
              <span class="visually-hidden">Actions</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {#each versions as b (b.file)}
            <tr>
              <td>
                {b.date}
                {#if b.latest}<span class="badge good">newest</span>{/if}
                {#if b.pinned}<span class="badge">pinned</span>{/if}
                <div class="muted file">{b.file}</div>
              </td>
              <td>{bytes(b.size_bytes)}</td>
              <td>{b.article_count.toLocaleString()}</td>
              <td>
                <span class={['badge', { good: b.index === 'ready', bad: b.index === 'missing' }]}>{index(b)}</span>
              </td>
              <td class="actions">
                <button
                  class="link"
                  disabled={action.pending}
                  onclick={() =>
                    act(
                      () => send('POST', `/api/admin/versions/${path(b)}/${b.pinned ? 'unpin' : 'pin'}`),
                      b.pinned ? 'Unpinned.' : 'Pinned.',
                    )}
                >
                  {b.pinned ? 'Unpin' : 'Pin'}
                </button>
                <button
                  class="link"
                  disabled={action.pending}
                  onclick={() =>
                    act(() => send('POST', `/api/admin/index/${path(b)}/rebuild`), 'Rebuilding the title index.')}
                >
                  Rebuild index
                </button>
                {#if !(b.latest && b.configured)}
                  <button class="link danger" onclick={() => remove(b)} disabled={action.pending}>Delete</button>
                {/if}
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </section>
  {:else}
    <p class="muted">No collections are installed. <a href="/settings/packs">Add a pack</a>, then update.</p>
  {/each}
</RemoteContent>

<ActionStatus {action} />

<style>
  .keep {
    width: 5rem;
  }
  .file {
    font-size: 0.8rem;
  }

  .actions {
    white-space: nowrap;
  }

  .actions button + button {
    margin-left: 0.8rem;
  }

  h2 .badge {
    margin-left: 0.4rem;
    font-weight: 400;
  }

  section.card {
    overflow-x: auto;
  }
</style>
