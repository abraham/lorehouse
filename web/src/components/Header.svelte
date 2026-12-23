<script lang="ts">
  import { dismissible } from '../lib/dismiss';
  import { Action } from '../lib/remote.svelte';
  import { loginURL, route } from '../lib/router.svelte';
  import { session, signOut } from '../lib/session.svelte';
  import SearchBox from './SearchBox.svelte';

  let { query = '' }: { query?: string } = $props();
  const signingOut = new Action();
  let menu: HTMLDetailsElement | undefined = $state();
  const who = $derived(session.data ? session.data.name || session.data.email : '');
  // The first character, not the first UTF-16 unit, which can be half an emoji.
  const initial = $derived(([...who][0] ?? '?').toUpperCase());

  $effect(() => {
    void route.path;
    if (menu) menu.open = false;
  });
</script>

<header>
  <a class="brand" href="/">Lorehouse</a>
  <a class="collections" href="/collections" aria-current={route.path === '/collections' ? 'page' : undefined}>
    Collections
  </a>
  {#if route.path !== '/'}
    <div class="search"><SearchBox value={query} /></div>
  {/if}
  <nav aria-label="Account">
    {#if session.data}
      <details class="menu" bind:this={menu} {@attach dismissible}>
        <!-- The label starts with the visible name, for voice control. -->
        <summary aria-label="{who}, Account menu">
          <span class="avatar" aria-hidden="true">{initial}</span>
          <span class="name">{who}</span>
        </summary>
        <ul>
          <li><a href="/me">Bookmarks</a></li>
          <li><a href="/me/reading">Reading list</a></li>
          <li><a href="/me/history">History</a></li>
          <li><a href="/me/account">Account</a></li>
          {#if session.data.is_admin}<li><a href="/settings">Settings</a></li>{/if}
          <li>
            <button class="link" onclick={() => signingOut.perform(signOut)} disabled={signingOut.pending}>
              {signingOut.pending ? 'Signing out…' : 'Sign out'}
            </button>
          </li>
        </ul>
      </details>
    {:else if session.data === null}
      <a class="signin" href={loginURL()}>Sign in</a>
    {/if}
  </nav>
</header>
{#if signingOut.error}<p class="notice" role="alert">{signingOut.error.message}</p>{/if}

<style>
  header {
    position: sticky;
    top: 0;
    z-index: 30;
    display: flex;
    align-items: center;
    gap: 1rem;
    /* As tall without the search box (on Home) as with it: its 2.625rem
       input, the padding and the border. */
    min-height: calc(2.625rem + 1.2rem + 1px);
    padding: 0.6rem 1.25rem;
    background: var(--bg);
    border-bottom: 1px solid var(--border);
  }

  .brand {
    font-weight: 700;
    font-size: 1.15rem;
    text-decoration: none;
    color: var(--fg);
  }

  .collections {
    color: var(--muted);
    font-weight: 600;
    text-decoration: none;
  }

  .collections:hover,
  .collections[aria-current='page'] {
    color: var(--fg);
  }

  .search {
    flex: 1;
    max-width: 32rem;
  }

  nav {
    margin-left: auto;
  }

  .signin {
    font-weight: 600;
  }

  .menu {
    position: relative;
  }

  summary {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    cursor: pointer;
    list-style: none;
  }

  summary::-webkit-details-marker {
    display: none;
  }

  .avatar {
    display: grid;
    place-items: center;
    width: 2rem;
    height: 2rem;
    border-radius: 50%;
    background: var(--accent);
    color: var(--bg);
    font-weight: 700;
  }

  .menu ul {
    position: absolute;
    right: 0;
    z-index: 40;
    min-width: 12rem;
    margin: 0.4rem 0 0;
    padding: 0.3rem;
    list-style: none;
    background: var(--card);
    border: 1px solid var(--border);
    border-radius: 0.6rem;
    box-shadow: 0 8px 24px var(--shadow);
  }

  .menu li > * {
    display: block;
    width: 100%;
    text-align: left;
    padding: 0.45rem 0.7rem;
    border-radius: 0.4rem;
    text-decoration: none;
    color: var(--fg);
  }

  .menu li > *:hover {
    background: var(--hover);
  }

  .notice {
    margin: 0;
    padding: 0.5rem 1.25rem;
    background: var(--warn-bg);
  }

  @media (max-width: 640px) {
    .name {
      display: none;
    }
  }
</style>
