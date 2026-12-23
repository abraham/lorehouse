<script lang="ts">
  // The signed-in user's own pages, loaded only when visited.
  import { loginURL, route } from '../../lib/router.svelte';
  import { loadServerPrefs } from '../../lib/prefs.svelte';
  import { loadSession, session } from '../../lib/session.svelte';
  import RemoteContent from '../../components/RemoteContent.svelte';
  import Account from './Account.svelte';
  import Bookmarks from './Bookmarks.svelte';
  import History from './History.svelte';

  const tabs = [
    { path: '/me', label: 'Bookmarks', page: bookmarks },
    { path: '/me/reading', label: 'Reading list', page: reading },
    { path: '/me/history', label: 'History', page: history },
    { path: '/me/account', label: 'Account', page: account },
  ];
  const tab = $derived(route.path.replace(/\/$/, '') || '/me');
  const current = $derived(tabs.find((t) => t.path === tab));
</script>

{#snippet bookmarks()}<Bookmarks list="bookmarks" />{/snippet}
{#snippet reading()}<Bookmarks list="reading" />{/snippet}
{#snippet history()}<History />{/snippet}
{#snippet account()}<Account />{/snippet}

<svelte:head><title>{current?.label ?? 'My library'} – Lorehouse</title></svelte:head>

<div class="page">
  <h1>My library</h1>
  <RemoteContent remote={session} what="your account" retry={() => loadSession().then(loadServerPrefs)}>
    {#snippet children(me)}
      {#if !me}
        <p><a href={loginURL()}>Sign in</a> to see your bookmarks, reading list and history.</p>
      {:else}
        <nav class="tabs" aria-label="My library">
          {#each tabs as t (t.path)}
            <a href={t.path} aria-current={tab === t.path ? 'page' : undefined}>{t.label}</a>
          {/each}
        </nav>
        {#if current}
          {@render current.page()}
        {:else}
          <p>Page not found. <a href="/me">Back to your bookmarks</a></p>
        {/if}
      {/if}
    {/snippet}
  </RemoteContent>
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
