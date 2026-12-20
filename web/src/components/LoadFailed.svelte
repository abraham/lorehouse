<script lang="ts">
  // A lazily loaded page didn't load: usually an update replaced its chunk
  // under an open tab, or the connection dropped. A reload fixes both.
  import { page } from '../lib/location';
  let { error }: { error: unknown } = $props();
</script>

<div class="page" role="alert">
  <h1>This page didn’t load</h1>
  <p>Lorehouse may have been updated since this tab opened, or the connection dropped.</p>
  <p class="muted">{error instanceof Error ? error.message : String(error)}</p>
  <p><button onclick={() => page.reload()}>Reload</button></p>
</div>

<style>
  .page {
    max-width: 40rem;
    margin: 4rem auto;
    padding: 0 1.25rem;
  }
</style>
