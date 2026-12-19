<script lang="ts">
  // Placeholder shell: client-side routes for /, /search, /wiki/*, /me/* and
  // /settings/*, a readiness indicator, and sign-in. The real screens come later.
  type Me = { name: string; email: string; is_admin: boolean; admin_fresh: boolean; csrf_token: string };

  let path = $state(location.pathname);
  let query = $state(new URLSearchParams(location.search).get('q') ?? '');
  let status = $state<'checking' | 'ready' | 'starting' | 'offline'>('checking');
  // signed-out shows "Sign in"; unavailable (sign-in not configured or the provider is down) hides it.
  let auth = $state<'checking' | 'signed-in' | 'signed-out' | 'unavailable'>('checking');
  let me = $state<Me | null>(null);
  let whoami = $state<string>('');
  let notice = $state('');

  async function loadMe() {
    try {
      const res = await fetch('/api/me', { cache: 'no-store' });
      if (res.ok) {
        me = await res.json();
        auth = 'signed-in';
      } else {
        me = null;
        auth = res.status === 401 ? 'signed-out' : 'unavailable';
      }
    } catch {
      auth = 'unavailable';
    }
  }

  // Writes send the CSRF token from /api/me; the browser adds the Origin header.
  async function write(url: string): Promise<Response> {
    return fetch(url, { method: 'POST', headers: { 'X-CSRF-Token': me?.csrf_token ?? '' } });
  }

  async function signOut() {
    const res = await write('/auth/logout').catch(() => null);
    if (!res?.ok) {
      notice = 'Couldn’t sign out. Reload the page and try again.';
      return;
    }
    const body = await res.json().catch(() => ({ redirect: '/' }));
    location.assign(body.redirect ?? '/');
  }

  async function revokeOthers() {
    const res = await write('/api/me/sessions/revoke-others');
    notice = res.ok ? `Signed out ${(await res.json()).revoked} other session(s).` : 'That didn’t work. Reload and try again.';
  }

  async function revokeAll() {
    const res = await write('/api/admin/sessions/revoke-all');
    if (res.ok) location.assign('/');
    else notice = 'That didn’t work. Reload and try again.';
  }

  async function loadWhoami() {
    const res = await fetch('/api/admin/whoami', { cache: 'no-store' });
    const body = await res.json();
    if (res.status === 401 && body.step_up) location.assign(body.login_url);
    whoami = JSON.stringify(body, null, 2);
  }

  const loginHref = $derived(`/auth/login?rd=${encodeURIComponent(path + location.search)}`);

  function navigate(to: string) {
    history.pushState(null, '', to);
    const url = new URL(to, location.href);
    path = url.pathname;
    query = url.searchParams.get('q') ?? '';
  }

  function onClick(event: MouseEvent) {
    const link = (event.target as HTMLElement).closest('a');
    if (!link || link.origin !== location.origin || event.metaKey || event.ctrlKey || event.shiftKey) return;
    // Sign-in and the protected pages are full page loads, so the server can check the session.
    if (/^\/(auth|me|settings)(\/|$)/.test(link.pathname)) return;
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
    loadMe();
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

  $effect(() => {
    if (section === 'settings' && auth === 'signed-in') loadWhoami();
  });
</script>

<svelte:document onclick={onClick} />

<header>
  <a class="brand" href="/">Lorehouse</a>
  <nav>
    <span class="status {status}" title="Content server status">{status}</span>
    {#if auth === 'signed-in' && me}
      <a href="/me">{me.name || me.email}</a>
      {#if me.is_admin}<a href="/settings">Settings</a>{/if}
      <button class="link" onclick={signOut}>Sign out</button>
    {:else if auth === 'signed-out'}
      <a href={loginHref}>Sign in</a>
    {/if}
  </nav>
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
      {#if me}
        <p>Signed in as <strong>{me.name || me.email}</strong>{me.is_admin ? ' (admin)' : ''}.</p>
        <p>Bookmarks, the reading list and history are on the way.</p>
        <button onclick={revokeOthers}>Sign out other devices</button>
      {:else}
        <p>Loading…</p>
      {/if}
    {:else}
      <h1>Settings</h1>
      <p>The settings screens are on the way. This is what the server sees for your request:</p>
      <pre>{whoami || 'Loading…'}</pre>
      <button onclick={revokeAll}>Sign out all sessions</button>
    {/if}
    {#if notice}<p class="notice">{notice}</p>{/if}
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

  nav {
    display: flex;
    align-items: center;
    gap: 1rem;
  }

  button.link {
    background: none;
    color: var(--accent);
    padding: 0;
    text-decoration: underline;
  }

  pre {
    overflow-x: auto;
    font-size: 0.8rem;
    padding: 1rem;
    border-radius: 0.6rem;
    background: var(--bg);
  }

  .notice {
    color: var(--fg);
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
