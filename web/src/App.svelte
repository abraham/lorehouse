<script lang="ts">
  // Placeholder shell: client-side routes for /, /search, /wiki/*, /me/* and
  // /settings/*, plus a readiness indicator. The real screens come later.
  let path = $state(location.pathname);
  let query = $state(new URLSearchParams(location.search).get('q') ?? '');
  let status = $state<'checking' | 'ready' | 'starting' | 'offline'>('checking');

  function navigate(to: string) {
    history.pushState(null, '', to);
    const url = new URL(to, location.href);
    path = url.pathname;
    query = url.searchParams.get('q') ?? '';
  }

  function onClick(event: MouseEvent) {
    const link = (event.target as HTMLElement).closest('a');
    if (!link || link.origin !== location.origin || event.metaKey || event.ctrlKey || event.shiftKey) return;
    event.preventDefault();
    navigate(link.pathname + link.search);
  }

  function onSubmit(event: SubmitEvent) {
    event.preventDefault();
    navigate(`/search?q=${encodeURIComponent(query)}`);
  }

  async function checkReady() {
    try {
      const res = await fetch('/readyz', { cache: 'no-store' });
      status = res.ok ? 'ready' : 'starting';
    } catch {
      status = 'offline';
    }
  }

  $effect(() => {
    checkReady();
    const timer = setInterval(checkReady, 10_000);
    const onPop = () => {
      path = location.pathname;
      query = new URLSearchParams(location.search).get('q') ?? '';
    };
    addEventListener('popstate', onPop);
    return () => {
      clearInterval(timer);
      removeEventListener('popstate', onPop);
    };
  });

  const section = $derived(
    path === '/search'
      ? 'search'
      : path.startsWith('/wiki/')
        ? 'reader'
        : path === '/me' || path.startsWith('/me/')
          ? 'me'
          : path === '/settings' || path.startsWith('/settings/')
            ? 'settings'
            : 'home',
  );
</script>

<svelte:document onclick={onClick} />

<header>
  <a class="brand" href="/">Lorehouse</a>
  <span class="status {status}" title="Content server status">{status}</span>
</header>

<main>
  <form role="search" onsubmit={onSubmit}>
    <input type="search" name="q" placeholder="Search" aria-label="Search" bind:value={query} />
    <button type="submit">Search</button>
  </form>

  <section class="card">
    {#if section === 'home'}
      <h1>An offline reader for Kiwix ZIM packs</h1>
      <p>Search, the reader and personal lists are on the way. This is the app shell.</p>
    {:else if section === 'search'}
      <h1>Search</h1>
      <p>Results for <strong>{query || '…'}</strong> will appear here.</p>
    {:else if section === 'reader'}
      <h1>Reader</h1>
      <p>Articles will open here: <code>{decodeURIComponent(path.slice('/wiki/'.length))}</code></p>
    {:else if section === 'me'}
      <h1>My library</h1>
      <p>Bookmarks, the reading list and history need sign-in, which isn't available yet.</p>
    {:else}
      <h1>Settings</h1>
      <p>Settings need an admin sign-in, which isn't available yet.</p>
    {/if}
  </section>
</main>

<style>
  header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 1rem 1.5rem;
    border-bottom: 1px solid var(--border);
  }

  .brand {
    font-weight: 700;
    font-size: 1.25rem;
    text-decoration: none;
  }

  .status {
    font-size: 0.8rem;
    padding: 0.15rem 0.6rem;
    border-radius: 999px;
    border: 1px solid var(--border);
    color: var(--muted);
  }

  .status.ready {
    color: #2e7d32;
    border-color: currentColor;
  }

  .status.offline {
    color: #c62828;
    border-color: currentColor;
  }

  main {
    max-width: 44rem;
    margin: 3rem auto;
    padding: 0 1.5rem;
  }

  form {
    display: flex;
    gap: 0.5rem;
  }

  input {
    flex: 1;
    font: inherit;
    padding: 0.7rem 1rem;
    border-radius: 0.6rem;
    border: 1px solid var(--border);
    background: var(--card);
    color: inherit;
  }

  button {
    font: inherit;
    padding: 0.7rem 1.2rem;
    border-radius: 0.6rem;
    border: 0;
    background: var(--accent);
    color: var(--bg);
    cursor: pointer;
  }

  .card {
    margin-top: 2rem;
    padding: 1.5rem;
    border-radius: 0.8rem;
    background: var(--card);
    border: 1px solid var(--border);
  }

  h1 {
    margin-top: 0;
    font-size: 1.4rem;
  }

  p {
    color: var(--muted);
  }
</style>
