<script lang="ts">
  import { prefetchArticle } from './lib/api';
  import { loadBooks } from './lib/books.svelte';
  import { applyPrefs, loadServerPrefs, prefs } from './lib/prefs.svelte';
  import { navigate, param, route, sync } from './lib/router.svelte';
  import { loadSession, session } from './lib/session.svelte';
  import Header from './components/Header.svelte';
  import LoadFailed from './components/LoadFailed.svelte';
  import Home from './routes/Home.svelte';
  import NotFound from './routes/NotFound.svelte';
  import Reader from './routes/Reader.svelte';
  import Search from './routes/Search.svelte';

  // The signed-in pages and Settings are separate chunks, so the public
  // bundle stays small.
  const loadMe = () => import('./routes/me/MyLibrary.svelte');
  const loadSettings = () => import('./routes/settings/Settings.svelte');

  const section = $derived.by(() => {
    const p = route.path;
    if (p === '/') return 'home';
    if (p === '/search') return 'search';
    if (p.startsWith('/wiki/')) return 'reader';
    if (p === '/me' || p.startsWith('/me/')) return 'me';
    if (p === '/settings' || p.startsWith('/settings/')) return 'settings';
    return 'notfound';
  });

  $effect(() => {
    loadSession().then(loadServerPrefs);
    loadBooks();
    addEventListener('popstate', sync);
    return () => removeEventListener('popstate', sync);
  });

  $effect(() => {
    void [prefs.theme, prefs.font_size, prefs.width];
    applyPrefs();
  });

  // Same-origin links to the app's own pages are routed here; the rest
  // (sign-in, Settings, kiwix-serve, the API) are full page loads.
  function routed(url: URL): boolean {
    if (url.origin !== location.origin) return false;
    const p = url.pathname;
    if (p === '/' || p === '/search' || p.startsWith('/wiki/')) return true;
    // /me and /settings need a session (and Settings the admin group); the
    // server checks that on the first load, then their pages switch client-side.
    if (session.status === 'signed-in' && (p === '/me' || p.startsWith('/me/'))) return true;
    const inSettings = (path: string) => path === '/settings' || path.startsWith('/settings/');
    return inSettings(p) && inSettings(location.pathname);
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
    if (link?.pathname.startsWith('/wiki/') && link.origin === location.origin) {
      hoverTimer = setTimeout(() => prefetchArticle(link.href), hoverDelay);
    }
  }
</script>

<svelte:document onclick={onClick} onmouseover={onHover} />
<svelte:window onhashchange={sync} />

<Header query={section === 'search' ? param('q') : ''} />

<main>
  {#if section === 'home'}
    <Home />
  {:else if section === 'search'}
    <Search />
  {:else if section === 'reader'}
    <Reader />
  {:else if section === 'me'}
    {#await loadMe() then m}
      <m.default />
    {:catch error}
      <LoadFailed {error} />
    {/await}
  {:else if section === 'settings'}
    {#await loadSettings() then m}
      <m.default />
    {:catch error}
      <LoadFailed {error} />
    {/await}
  {:else}
    <NotFound />
  {/if}
</main>
