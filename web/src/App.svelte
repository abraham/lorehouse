<script lang="ts">
  import { untrack } from 'svelte';
  import { prefetchArticle } from './lib/api';
  import { applyPrefs, prefs } from './lib/prefs.svelte';
  import { announcer, navigate, param, popped, route, sectionOf, sync } from './lib/router.svelte';
  import { session } from './lib/session.svelte';
  import Header from './components/Header.svelte';
  import LoadFailed from './components/LoadFailed.svelte';
  import Home from './routes/Home.svelte';
  import NotFound from './routes/NotFound.svelte';
  import Reader from './routes/Reader.svelte';
  import Search from './routes/Search.svelte';
  import Collections from './routes/Collections.svelte';
  import Developers from './routes/Developers.svelte';

  // The signed-in pages and Settings are separate chunks, so the public
  // bundle stays small.
  const loadMe = () => import('./routes/me/MyLibrary.svelte');
  const loadSettings = () => import('./routes/settings/Settings.svelte');

  const section = $derived(sectionOf(route.path));

  // A page that throws while rendering shows an error in place of itself,
  // not a blank app; going to another page tries again.
  let retry: (() => void) | undefined;
  $effect(() => {
    void route.path;
    untrack(() => retry?.());
    retry = undefined;
  });

  $effect(() => {
    void [prefs.theme, prefs.font_size, prefs.width];
    applyPrefs();
  });

  // Same-origin links to the app's own pages are routed here; the rest
  // (sign-in, Settings, kiwix-serve, the API) are full page loads.
  function routed(url: URL): boolean {
    if (url.origin !== location.origin) return false;
    // /me and /settings need a session (and Settings the admin group); the
    // server checks that on the first load, then their pages switch client-side.
    switch (sectionOf(url.pathname)) {
      case 'home':
      case 'search':
      case 'collections':
      case 'developers':
      case 'reader':
        return true;
      case 'me':
        return !!session.data;
      case 'settings':
        return sectionOf(location.pathname) === 'settings';
      default:
        return false;
    }
  }

  function onClick(event: MouseEvent) {
    if (
      event.defaultPrevented ||
      event.button !== 0 ||
      event.metaKey ||
      event.ctrlKey ||
      event.shiftKey ||
      event.altKey
    )
      return;
    const link = (event.target as Element).closest('a');
    if (!link || link.target || link.hasAttribute('download')) return;
    const url = new URL(link.href);
    if (!routed(url)) return;
    // A link to a heading on this page: let the browser scroll.
    if (url.pathname === location.pathname && url.search === location.search && url.hash) {
      queueMicrotask(sync);
      return;
    }
    event.preventDefault();
    navigate(url.pathname + url.search + url.hash);
  }

  let main: HTMLElement;

  // Without changing the URL: a #main hash would be the reader's to scroll to.
  function skip(event: MouseEvent) {
    event.preventDefault();
    main.focus();
  }

  // Prefetch an article once the pointer rests on its link, not on every link
  // it crosses on the way somewhere else.
  const hoverDelay = 100;
  let hovered: HTMLAnchorElement | null = null;
  let hoverTimer: ReturnType<typeof setTimeout> | undefined;

  function onHover(event: MouseEvent) {
    const link = (event.target as Element).closest?.('a') ?? null;
    if (link === hovered) return;
    hovered = link;
    clearTimeout(hoverTimer);
    if (link && link.origin === location.origin && sectionOf(link.pathname) === 'reader') {
      hoverTimer = setTimeout(() => prefetchArticle(link.href), hoverDelay);
    }
  }
</script>

{#snippet loadingPage()}<p class="muted loading" aria-live="polite">Loading…</p>{/snippet}

<svelte:document onclick={onClick} onmouseover={onHover} />
<svelte:window onhashchange={sync} onpopstate={popped} />

<a class="skip" href="#main" onclick={skip}>Skip to content</a>
<Header query={section === 'search' ? param('q') : ''} />

<main id="main" tabindex="-1" bind:this={main}>
  <svelte:boundary onerror={(_, reset) => (retry = reset)}>
    {#if section === 'home'}
      <Home />
    {:else if section === 'search'}
      <Search />
    {:else if section === 'collections'}
      <Collections />
    {:else if section === 'developers'}
      <Developers />
    {:else if section === 'reader'}
      <Reader />
    {:else if section === 'me'}
      {#await loadMe()}
        {@render loadingPage()}
      {:then m}
        <m.default />
      {:catch error}
        <LoadFailed {error} />
      {/await}
    {:else if section === 'settings'}
      {#await loadSettings()}
        {@render loadingPage()}
      {:then m}
        <m.default />
      {:catch error}
        <LoadFailed {error} />
      {/await}
    {:else}
      <NotFound />
    {/if}
    {#snippet failed(error, reset)}
      <div class="failed" role="alert">
        <h1>Something went wrong</h1>
        <p>This page hit an error. Trying again often works; if not, reload.</p>
        <p class="muted">{error instanceof Error ? error.message : String(error)}</p>
        <p>
          <button
            onclick={() => {
              retry = undefined;
              reset();
            }}
          >
            Try again
          </button>
        </p>
      </div>
    {/snippet}
  </svelte:boundary>
</main>

<footer>
  Made by <a href="https://abrah.am" rel="noreferrer">Abraham Williams</a> ·
  <a href="https://github.com/abraham/lorehouse" rel="noreferrer">Source on GitHub</a> ·
  <a href="/developers">API</a> ·
  <a href="https://github.com/abraham/lorehouse/blob/main/LICENSE" rel="noreferrer">MIT license</a>
</footer>

<div class="visually-hidden" aria-live="polite" aria-atomic="true">{announcer.text}</div>

<style>
  .loading {
    text-align: center;
    margin: 4rem 1.25rem;
  }

  .skip {
    position: absolute;
    top: -10rem;
    left: 0.5rem;
    z-index: 50;
    padding: 0.5rem 0.8rem;
    background: var(--card);
    color: var(--fg);
    border: 1px solid var(--border);
    border-radius: 0.4rem;
  }

  .skip:focus {
    top: 0.5rem;
  }

  .failed {
    max-width: 40rem;
    margin: 4rem auto;
    padding: 0 1.25rem;
  }

  /* Focused by code after a page change or the skip link, never for typing into. */
  main:focus {
    outline: none;
  }

  footer {
    padding: 1.5rem 1.25rem;
    border-top: 1px solid var(--border);
    color: var(--muted);
    font-size: 0.85rem;
    text-align: center;
  }

  footer a {
    color: inherit;
  }

  footer a:hover {
    color: var(--fg);
  }
</style>
