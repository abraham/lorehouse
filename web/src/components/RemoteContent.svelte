<script lang="ts" generics="T">
  // Shows something loaded in every state: loading, why it failed with a way
  // to try again, and the data. Data from before stays through a refresh.
  import type { Snippet } from 'svelte';
  import type { Remote } from '../lib/remote.svelte';

  let {
    remote,
    what,
    retry,
    children,
    loading = 'Loading…',
    paged = false,
  }: {
    remote: Remote<T>;
    /** Completes “Couldn’t load …”. */
    what: string;
    retry: () => void;
    /** Left out where only the failure needs showing. */
    children?: Snippet<[T]>;
    /** Empty when the page itself says it's loading. */
    loading?: string;
    /** Whether later requests add to the data: their state shows below it. */
    paged?: boolean;
  } = $props();

  const waiting = $derived(remote.data === undefined ? !remote.error : paged && remote.pending);
</script>

{#snippet failure(error: Error)}
  <p class="error" role="alert">
    Couldn’t load {what}: {error.message}
    <button class="link" onclick={retry}>Try again</button>
  </p>
{/snippet}

{#if remote.error && !paged}{@render failure(remote.error)}{/if}
{#if remote.data !== undefined}{@render children?.(remote.data)}{/if}
{#if remote.error && paged}{@render failure(remote.error)}{/if}
{#if waiting && loading}<p class="muted" aria-live="polite">{loading}</p>{/if}
