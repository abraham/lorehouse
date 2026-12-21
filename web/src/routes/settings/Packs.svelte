<script lang="ts">
  // The packs Lorehouse keeps up to date, and the upstream catalog to add more from.
  import { request } from '../../lib/api';
  import { languageName } from '../../lib/collections.svelte';
  import { admin, bytes, saveSettings, type Pack } from './state.svelte';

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
  let entries = $state<Entry[]>([]);
  let total = $state(0);
  let facets = $state<Facets | null>(null);
  let loading = $state(false);
  let error = $state('');
  let facetsError = $state('');
  let notice = $state('');
  // One save at a time: each sends the whole list, so a second sent before the
  // first answers would leave out the first's change.
  let saving = $state(false);
  let current: AbortController | undefined;
  let typing: ReturnType<typeof setTimeout> | undefined;

  $effect(() => {
    request<Facets>('/api/admin/catalog/facets')
      .then((f) => (facets = f))
      .catch((err) => (facetsError = err instanceof Error ? err.message : String(err)));
    // Leaving the page cancels the catalog request in flight.
    return () => current?.abort();
  });

  $effect(() => {
    const params = new URLSearchParams({ q: q.trim(), lang, category, count: '50' });
    clearTimeout(typing);
    typing = setTimeout(() => browse(params, 0), 250);
    return () => clearTimeout(typing);
  });

  async function browse(params: URLSearchParams, start: number) {
    current?.abort();
    const ctl = new AbortController();
    current = ctl;
    loading = true;
    error = '';
    params.set('start', String(start));
    try {
      const page = await request<{ total: number; entries: Entry[] }>(`/api/admin/catalog?${params}`, {
        signal: ctl.signal,
      });
      if (ctl.signal.aborted) return;
      entries = start ? [...entries, ...page.entries] : page.entries;
      total = page.total;
    } catch (err) {
      if (!ctl.signal.aborted) error = err instanceof Error ? err.message : String(err);
    } finally {
      if (!ctl.signal.aborted) loading = false;
    }
  }

  const packs = $derived(admin.settings?.packs ?? []);
  const has = (e: { name: string; flavour: string }) => packs.some((p) => p.name === e.name && p.flavour === e.flavour);

  async function setPacks(next: Pack[], done: string) {
    if (saving) return;
    saving = true;
    notice = '';
    try {
      await saveSettings({ packs: next });
      notice = done;
    } catch (err) {
      notice = err instanceof Error ? err.message : String(err);
    } finally {
      saving = false;
    }
  }
</script>

<section>
  <h2>Kept up to date</h2>
  {#if packs.length === 0}
    <p class="muted">No packs yet. Add some from the catalog below; the next update downloads them.</p>
  {:else}
    <table>
      <thead><tr><th>Name</th><th>Flavour</th><th><span class="visually-hidden">Actions</span></th></tr></thead>
      <tbody>
        {#each packs as p (p.name + p.flavour)}
          <tr>
            <td>{p.name}</td>
            <td>{p.flavour || '–'}</td>
            <td>
              <button
                class="link danger"
                disabled={saving}
                onclick={() =>
                  confirm(`Stop updating ${p.name}? Installed versions stay until you delete them.`) &&
                  setPacks(
                    packs.filter((x) => x !== p),
                    `${p.name} removed.`,
                  )}
              >
                Remove
              </button>
            </td>
          </tr>
        {/each}
      </tbody>
    </table>
  {/if}
  {#if notice}<p role="status">{notice}</p>{/if}
</section>

<section>
  <h2>Kiwix catalog</h2>
  <div class="row filters">
    <input type="search" placeholder="Search the catalog" aria-label="Search the catalog" bind:value={q} />
    <select aria-label="Language" bind:value={lang}>
      <option value="">All languages</option>
      {#each facets?.languages ?? [{ code: 'eng', name: languageName('eng'), count: 0 }] as l (l.code)}
        <option value={l.code}>{l.name}{l.count ? ` (${l.count})` : ''}</option>
      {/each}
    </select>
    <select aria-label="Category" bind:value={category}>
      <option value="">All categories</option>
      {#each facets?.categories ?? [] as c (c)}
        <option value={c}>{c}</option>
      {/each}
    </select>
  </div>
  {#if facetsError}<p class="error" role="alert">Couldn’t load the languages and categories: {facetsError}</p>{/if}
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  <p class="muted">
    {loading ? 'Loading…' : `${total.toLocaleString()} ${total === 1 ? 'collection' : 'collections'}`}
  </p>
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
            <button
              class="secondary"
              disabled={saving}
              onclick={() =>
                setPacks(
                  [...packs, { name: e.name, flavour: e.flavour }],
                  `${e.title} added; the next update downloads it.`,
                )}
            >
              Add
            </button>
          {/if}
        </div>
      </li>
    {/each}
  </ul>
  {#if entries.length < total}
    <button
      class="secondary"
      onclick={() => browse(new URLSearchParams({ q: q.trim(), lang, category, count: '50' }), entries.length)}
    >
      More
    </button>
  {/if}
</section>

<style>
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
