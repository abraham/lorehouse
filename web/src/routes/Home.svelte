<script lang="ts">
  import { content } from '../lib/api';
  import { currentCollections, library } from '../lib/collections.svelte';
  import { prefs, savePrefs } from '../lib/prefs.svelte';
  import { navigate } from '../lib/router.svelte';
  import CollectionPicker from '../components/CollectionPicker.svelte';
  import SearchBox from '../components/SearchBox.svelte';

  let error = $state('');
  let rolling = $state(false);

  async function random() {
    rolling = true;
    error = '';
    try {
      navigate((await content.random(prefs.default_collection || undefined)).url);
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    } finally {
      rolling = false;
    }
  }
</script>

<svelte:head><title>Lorehouse</title></svelte:head>

<section class="hero">
  <h1>Lorehouse</h1>
  {#if library.loaded && currentCollections().length === 0}
    <p class="empty">
      {library.error
        ? `The library couldn’t be loaded: ${library.error}`
        : 'No collections are installed yet. Admins add packs in Settings.'}
    </p>
  {:else}
    <SearchBox large autofocus collection={prefs.default_collection} />
    <div class="row">
      <!-- Shows the synced preference and saves only what the user picks, so
           preferences arriving from the server are never written back over. -->
      <CollectionPicker
        bind:value={() => prefs.default_collection, (collection) => savePrefs({ default_collection: collection })}
        label="Search in"
        all="All collections"
      />
      <button class="secondary" onclick={random} disabled={rolling}>Random article</button>
    </div>
    {#if error}<p class="error" role="alert">{error}</p>{/if}
    <p class="hint">Press <kbd>/</kbd> anywhere to search.</p>
  {/if}
</section>

<style>
  .hero {
    max-width: 40rem;
    margin: 12vh auto 2rem;
    padding: 0 1.25rem;
    text-align: center;
  }

  h1 {
    font-size: 2.6rem;
    margin: 0 0 1.5rem;
    letter-spacing: -0.02em;
  }

  .row {
    display: flex;
    justify-content: center;
    gap: 0.75rem;
    flex-wrap: wrap;
    margin-top: 1rem;
  }

  .hint {
    color: var(--muted);
    font-size: 0.9rem;
  }
</style>
