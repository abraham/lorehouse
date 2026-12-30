<script lang="ts">
  // The Kiwix catalog, to add packs from. Added ones are downloaded and kept up to date.
  import { request } from '../../lib/api';
  import ActionStatus from '../../components/ActionStatus.svelte';
  import RemoteContent from '../../components/RemoteContent.svelte';
  import { languageName } from '../../lib/packs.svelte';
  import { Action, Remote } from '../../lib/remote.svelte';
  import { admin, bytes, loadSettings, saveSettings } from './state.svelte';

  type Entry = {
    name: string;
    flavour: string;
    title: string;
    summary: string;
    language: string;
    category: string;
    date: string;
    size_bytes: number;
    article_count: number;
  };
  type Facets = { languages: { code: string; name: string; count: number }[]; categories: string[] };

  let q = $state('');
  let lang = $state('eng');
  let category = $state('');
  const catalog = new Remote<{ total: number; entries: Entry[] }>();
  const facets = new Remote<Facets>();
  // One save at a time: each sends the whole list, so a second sent before the
  // first answers would leave out the first's change.
  const saving = new Action();
  let typing: ReturnType<typeof setTimeout> | undefined;

  $effect(() => {
    loadFacets();
    // Leaving the page cancels the requests in flight.
    return () => {
      facets.cancel();
      catalog.cancel();
    };
  });

  const loadFacets = () => facets.run((signal) => request<Facets>('/api/admin/catalog/facets', { signal }));

  $effect(() => {
    void [q.trim(), lang, category];
    clearTimeout(typing);
    typing = setTimeout(() => browse(), 250);
    return () => clearTimeout(typing);
  });

  /** The first results, or the ones after those so far. */
  function browse(before: Entry[] = []) {
    const params = new URLSearchParams({ q: q.trim(), lang, category, count: '50', start: String(before.length) });
    return catalog.run(
      async (signal) => {
        const page = await request<{ total: number; entries: Entry[] }>(`/api/admin/catalog?${params}`, { signal });
        return { total: page.total, entries: [...before, ...page.entries] };
      },
      { keep: before.length ? 'always' : 'pending' },
    );
  }

  const packs = $derived(admin.settings.data?.packs ?? []);
  const has = (e: { name: string; flavour: string }) => packs.some((p) => p.name === e.name && p.flavour === e.flavour);

  // Only once the settings are loaded: this replaces the whole list.
  const add = (e: Entry) =>
    saving.perform(
      () => saveSettings({ packs: [...packs, { name: e.name, flavour: e.flavour }] }),
      `${e.title} added and queued for download.`,
    );
</script>

<section>
  <a href="/settings/library">← Library</a>
  <h2>Add a pack</h2>
  <p class="muted">
    Packs from the Kiwix catalog are downloaded, then kept up to date. If you already have a ZIM file, add it from the
    Library page instead.
  </p>
  {#if admin.settings.error}
    <RemoteContent remote={admin.settings} what="the settings" retry={loadSettings} />
  {/if}
  <div class="row filters">
    <input type="search" placeholder="Search the catalog" aria-label="Search the catalog" bind:value={q} />
    <select aria-label="Language" bind:value={lang}>
      <option value="">All languages</option>
      {#each facets.data?.languages ?? [{ code: 'eng', name: languageName('eng'), count: 0 }] as l (l.code)}
        <option value={l.code}>{l.name}{l.count ? ` (${l.count})` : ''}</option>
      {/each}
    </select>
    <select aria-label="Category" bind:value={category}>
      <option value="">All categories</option>
      {#each facets.data?.categories ?? [] as c (c)}
        <option value={c}>{c}</option>
      {/each}
    </select>
  </div>
  {#if facets.error}
    <p class="error" role="alert">
      Couldn’t load the languages and categories: {facets.error.message}
      <button class="link" onclick={loadFacets}>Try again</button>
    </p>
  {/if}
  {#if catalog.data || !catalog.error}
    <p class="muted" aria-live="polite">
      {#if catalog.pending || !catalog.data}
        Loading…
      {:else}
        {catalog.data.total.toLocaleString()} {catalog.data.total === 1 ? 'pack' : 'packs'}
      {/if}
    </p>
  {/if}
  <RemoteContent remote={catalog} what="the catalog" retry={() => browse(catalog.data?.entries)} loading="" paged>
    {#snippet children({ total, entries })}
      <ul class="entries">
        {#each entries as e (e.name + e.flavour)}
          <li class="card">
            <div class="row top">
              <strong>{e.title}</strong>
              {#if e.flavour}<span class="badge">{e.flavour}</span>{/if}
              <span class="badge">{languageName(e.language)}</span>
              {#if e.category}<span class="badge">{e.category}</span>{/if}
            </div>
            <p>{e.summary}</p>
            <div class="row">
              <span class="muted">
                {bytes(e.size_bytes)} · {e.article_count.toLocaleString()} articles · {e.date} · {e.name}
              </span>
              {#if has(e)}
                <span class="badge good">added</span>
              {:else}
                <button class="secondary" disabled={!admin.settings.data || saving.pending} onclick={() => add(e)}>
                  Add
                </button>
              {/if}
            </div>
          </li>
        {/each}
      </ul>
      {#if entries.length < total}
        <button class="secondary" onclick={() => browse(entries)} disabled={catalog.pending}> More </button>
      {/if}
    {/snippet}
  </RemoteContent>
</section>

<ActionStatus action={saving} pending="Saving…" />

<style>
  h2 {
    margin-top: 0.6rem;
  }

  .filters input {
    flex: 1;
    min-width: 12rem;
  }

  .entries {
    list-style: none;
    padding: 0;
    display: grid;
    gap: 0.7rem;
  }

  .entries p {
    margin: 0.4rem 0;
  }

  .row.top {
    gap: 0.4rem;
  }

  .entries .row {
    justify-content: space-between;
  }

  .entries .row.top {
    justify-content: flex-start;
  }
</style>
