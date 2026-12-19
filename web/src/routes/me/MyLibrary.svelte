<script lang="ts">
  // The signed-in user's own pages, loaded only when visited.
  import { loginURL, route } from '../../lib/router.svelte';
  import { session } from '../../lib/session.svelte';
  import Account from './Account.svelte';
  import Bookmarks from './Bookmarks.svelte';
  import History from './History.svelte';

  const tabs = [
    { path: '/me', label: 'Bookmarks' },
    { path: '/me/reading', label: 'Reading list' },
    { path: '/me/history', label: 'History' },
    { path: '/me/account', label: 'Account' },
  ];
  const tab = $derived(route.path.replace(/\/$/, '') || '/me');
</script>

<svelte:head><title>{tabs.find((t) => t.path === tab)?.label ?? 'My library'} – Lorehouse</title></svelte:head>

<div class="page">
  <h1>My library</h1>
  {#if session.status === 'checking'}
    <p class="muted">Loading…</p>
  {:else if session.status !== 'signed-in'}
    <p><a href={loginURL()}>Sign in</a> to see your bookmarks, reading list and history.</p>
  {:else}
    <nav class="tabs" aria-label="My library">
      {#each tabs as t (t.path)}
        <a href={t.path} aria-current={tab === t.path ? 'page' : undefined}>{t.label}</a>
      {/each}
    </nav>
    {#if tab === '/me'}
      <Bookmarks list="bookmarks" />
    {:else if tab === '/me/reading'}
      <Bookmarks list="reading" />
    {:else if tab === '/me/history'}
      <History />
    {:else if tab === '/me/account'}
      <Account />
    {:else}
      <p>Page not found. <a href="/me">Back to your bookmarks</a></p>
    {/if}
  {/if}
</div>

<style>
  .page {
    max-width: 46rem;
    margin: 2rem auto 4rem;
    padding: 0 1.25rem;
  }

  h1 {
    font-size: 1.6rem;
    margin: 0 0 1rem;
  }

  .tabs {
    display: flex;
    gap: 0.3rem;
    flex-wrap: wrap;
    border-bottom: 1px solid var(--border);
    margin-bottom: 1.25rem;
  }

  .tabs a {
    padding: 0.5rem 0.9rem;
    text-decoration: none;
    color: var(--muted);
    border-bottom: 2px solid transparent;
    margin-bottom: -1px;
  }

  .tabs a[aria-current='page'] {
    color: var(--fg);
    border-color: var(--accent);
    font-weight: 600;
  }
</style>
