<script lang="ts">
  // What became of the last action. It stays in view however far down the
  // page the button is.
  import type { Action } from '../lib/remote.svelte';

  let { action, pending = 'Working…' }: { action: Action; pending?: string } = $props();
</script>

{#if action.pending}
  <p class="notice waiting" role="status">{pending}</p>
{:else if action.error}
  <p class="notice error" role="alert">{action.error.message}</p>
{:else if action.data}
  <p class="notice" role="status">{action.data}</p>
{/if}

<style>
  .notice {
    position: sticky;
    bottom: 1rem;
    z-index: 5;
    margin: 0.8rem 0 0;
    padding: 0.7rem 1rem;
    border: 1px solid var(--border);
    border-radius: 0.5rem;
    background: var(--card);
    box-shadow: 0 2px 10px var(--shadow);
    overflow-wrap: anywhere;
  }

  .notice.error {
    border-color: currentColor;
  }

  /* Most answers come at once: don't flash. */
  .waiting {
    animation: wait 0.3s step-end;
  }

  @keyframes wait {
    from {
      visibility: hidden;
    }
  }
</style>
