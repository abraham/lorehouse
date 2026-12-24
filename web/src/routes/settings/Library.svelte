<script lang="ts">
  // The installed packs and their versions, the packs still to be downloaded,
  // and how many versions to keep.
  import ActionStatus from '../../components/ActionStatus.svelte';
  import RemoteContent from '../../components/RemoteContent.svelte';
  import { loadLibrary } from '../../lib/packs.svelte';
  import { Action } from '../../lib/remote.svelte';
  import { send } from '../../lib/session.svelte';
  import {
    admin,
    bytes,
    loadSettings,
    loadStatus,
    saveSettings,
    type InstalledVersion,
    type PackSetting,
  } from './state.svelte';

  const action = new Action();
  // The saved value until edited; a save brings back the server's.
  let keep = $derived(admin.settings.data?.keep ?? 0);

  // Each pack's versions, newest first (the server sorts them).
  const packs = $derived.by(() => {
    const out = new Map<string, InstalledVersion[]>();
    for (const v of admin.status.data?.versions ?? []) out.set(v.pack, [...(out.get(v.pack) ?? []), v]);
    return [...out.values()].map((versions) => ({ pack: versions[0], versions }));
  });
  const same = (a: PackSetting, b: PackSetting) => a.name === b.name && a.flavour === b.flavour;
  const waiting = $derived(
    (admin.settings.data?.packs ?? []).filter((p) => !admin.status.data?.versions.some((v) => same(v, p))),
  );

  // Readers' pages in this tab show the library too, so it's refetched as well.
  async function act(fn: () => Promise<unknown>, done: string) {
    if (await action.perform(fn, done)) await Promise.all([loadStatus(), loadLibrary()]);
  }

  // Only once the settings are loaded: this replaces the whole list.
  const stopUpdating = (pack: PackSetting, done: string) =>
    act(() => saveSettings({ packs: admin.settings.data!.packs.filter((p) => !same(p, pack)) }), done);

  // The server refuses to delete during an update, so don't ask to confirm it.
  async function remove(v: InstalledVersion, versions: InstalledVersion[]) {
    if (admin.status.data?.updater?.running) {
      action.fail(new Error(`Can’t delete ${v.file} while an update is running. Try again when it’s done.`));
      return;
    }
    let effect = 'Users don’t see this version.';
    if (versions.length === 1) effect = `It’s the only version, so users lose ${v.title}.`;
    else if (v.primary) effect = 'Users see this version now; they’ll get the latest of the others.';
    if (!confirm(`Delete ${v.file}? ${effect}`)) return;
    await act(() => send('DELETE', `/api/admin/versions/${path(v)}`), `Deleted ${v.file}.`);
  }

  const path = (v: InstalledVersion) => encodeURIComponent(v.file);

  const togglePin = (v: InstalledVersion) =>
    act(
      () => send('POST', `/api/admin/versions/${path(v)}/${v.pinned ? 'unpin' : 'pin'}`),
      v.pinned ? `Unpinned ${v.version}.` : `Pinned. Users now see ${v.version}.`,
    );

  function index(v: InstalledVersion): string {
    if (admin.index.version === v.version) return `building ${Math.round(admin.index.progress * 100)}%`;
    return v.index;
  }

  async function saveKeep(event: SubmitEvent) {
    event.preventDefault();
    await act(
      () => saveSettings({ keep }),
      `Keeping ${keep} ${keep === 1 ? 'version' : 'versions'} per pack from the next update.`,
    );
  }
</script>

<div class="row top">
  <h2>Packs</h2>
  <a class="button" href="/settings/library/add">Add pack</a>
</div>
<p class="muted">Users see each pack’s primary edition: its latest version, unless you pin another.</p>

<RemoteContent remote={admin.status} what="the library" retry={loadStatus}>
  {#each packs as { pack, versions } (pack.pack)}
    <section class="card">
      <div class="row top">
        <h3>
          {pack.title}
          <span class="badge">{pack.language}</span>
          {#if pack.flavour}<span class="badge">{pack.flavour}</span>{/if}
          {#if pack.configured}<span class="badge good">updated automatically</span>{/if}
        </h3>
        {#if pack.configured}
          <button
            class="link"
            disabled={!admin.settings.data || action.pending}
            onclick={() =>
              confirm(`Stop updating ${pack.title}? Installed versions stay until you delete them.`) &&
              stopUpdating(pack, `${pack.title} won’t be updated any more.`)}
          >
            Stop updating
          </button>
        {/if}
      </div>
      <p class="muted name">{pack.pack}</p>
      <table>
        <thead>
          <tr>
            <th>Version</th><th>Size</th><th>Articles</th><th>Title index</th><th>
              <span class="visually-hidden">Actions</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {#each versions as v (v.file)}
            <tr>
              <td>
                {v.date}
                {#if v.primary}<span class="badge good">primary</span>{/if}
                {#if v.latest}<span class="badge">latest</span>{/if}
                {#if v.pinned}<span class="badge">pinned</span>{/if}
                <div class="muted file">{v.file}</div>
              </td>
              <td>{bytes(v.size_bytes)}</td>
              <td>{v.article_count.toLocaleString()}</td>
              <td>
                <span class={['badge', { good: v.index === 'ready', bad: v.index === 'missing' }]}>{index(v)}</span>
              </td>
              <td class="actions">
                <button class="link" disabled={action.pending} onclick={() => togglePin(v)}>
                  {v.pinned ? 'Unpin' : 'Pin'}
                </button>
                <button
                  class="link"
                  disabled={action.pending}
                  onclick={() =>
                    act(() => send('POST', `/api/admin/index/${path(v)}/rebuild`), 'Rebuilding the title index.')}
                >
                  Rebuild index
                </button>
                {#if !(v.latest && v.configured)}
                  <button class="link danger" onclick={() => remove(v, versions)} disabled={action.pending}>
                    Delete
                  </button>
                {/if}
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </section>
  {/each}
  {#each waiting as p (p.name + p.flavour)}
    <section class="card">
      <div class="row top">
        <h3>
          {p.name}
          {#if p.flavour}<span class="badge">{p.flavour}</span>{/if}
        </h3>
        <button
          class="link danger"
          disabled={action.pending}
          onclick={() => confirm(`Remove ${p.name}?`) && stopUpdating(p, `${p.name} removed.`)}
        >
          Remove
        </button>
      </div>
      <p class="muted">Not downloaded yet. The <a href="/settings">dashboard</a> shows its progress.</p>
    </section>
  {/each}
  {#if packs.length + waiting.length === 0}
    <p class="muted">No packs yet. Add one from the Kiwix catalog to download it.</p>
  {/if}
</RemoteContent>

<section>
  <h2>Retention</h2>
  <RemoteContent remote={admin.settings} what="the settings" retry={loadSettings}>
    <form class="row" onsubmit={saveKeep}>
      <label>Versions to keep per pack <input type="number" min="1" max="100" bind:value={keep} class="keep" /></label>
      <button type="submit" disabled={action.pending}>Save</button>
    </form>
  </RemoteContent>
  <p class="muted">
    Older versions are deleted once the latest is installed; pinned ones are always kept. A download needs room for one
    more version.
  </p>
</section>

<ActionStatus {action} />

<style>
  .top {
    justify-content: space-between;
  }

  h2,
  h3 {
    margin: 0;
  }

  h3 {
    font-size: 1.1rem;
  }

  h3 .badge {
    margin-left: 0.4rem;
    font-weight: 400;
  }

  .keep {
    width: 5rem;
  }

  .name {
    margin: 0.2rem 0 0.6rem;
  }

  .name,
  .file {
    font-size: 0.8rem;
  }

  .actions {
    white-space: nowrap;
  }

  .actions button + button {
    margin-left: 0.8rem;
  }

  section.card {
    overflow-x: auto;
  }
</style>
