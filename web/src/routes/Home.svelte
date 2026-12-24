<script lang="ts">
  import { content } from '../lib/api';
  import { library, loadLibrary, packs } from '../lib/packs.svelte';
  import { prefs, savePrefs } from '../lib/prefs.svelte';
  import { Remote } from '../lib/remote.svelte';
  import { navigate } from '../lib/router.svelte';
  import type { ArticleRef } from '../lib/types';
  import PackPicker from '../components/PackPicker.svelte';
  import RemoteContent from '../components/RemoteContent.svelte';
  import SearchBox from '../components/SearchBox.svelte';

  const rolled = new Remote<ArticleRef>();

  async function random() {
    if (await rolled.run(() => content.random(prefs.default_pack || undefined))) navigate(rolled.data!.url);
  }

  // Leaving the page drops the answer, so it can't navigate away from the next one.
  $effect(() => () => rolled.cancel());
</script>

<svelte:head><title>Lorehouse</title></svelte:head>

<section class="hero">
  <h1>Lorehouse</h1>
  {#if library.error}
    <RemoteContent remote={library} what="the library" retry={loadLibrary} />
  {:else if library.data && packs().length === 0}
    <p class="empty">No packs are installed yet. Admins add packs in Settings.</p>
  {:else}
    <SearchBox large autofocus pack={prefs.default_pack} />
    <div class="row">
      <!-- Shows the synced preference and saves only what the user picks, so
           preferences arriving from the server are never written back over. -->
      <PackPicker
        bind:value={() => prefs.default_pack, (pack) => savePrefs({ default_pack: pack })}
        label="Search in"
        all="All packs"
      />
      <button class="secondary" onclick={random} disabled={rolled.pending}>Random article</button>
    </div>
    {#if rolled.error}<p class="error" role="alert">Couldn’t open a random article: {rolled.error.message}</p>{/if}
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
