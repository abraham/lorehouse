<script lang="ts">
  // Admin settings: a lazily loaded chunk. Every page shares the status,
  // the settings and the live event stream from state.svelte.ts.
  import { route } from '../../lib/router.svelte';
  import { admin, connect, loadSettings, loadStatus } from './state.svelte';
  import AddPack from './AddPack.svelte';
  import Dashboard from './Dashboard.svelte';
  import Library from './Library.svelte';
  import Logs from './Logs.svelte';
  import MCP from './MCP.svelte';
  import Notifications from './Notifications.svelte';
  import Schedule from './Schedule.svelte';
  import Users from './Users.svelte';

  const tabs = [
    { path: '/settings', label: 'Dashboard', page: Dashboard },
    { path: '/settings/library', label: 'Library', page: Library },
    { path: '/settings/schedule', label: 'Schedule & limits', page: Schedule },
    { path: '/settings/notifications', label: 'Notifications', page: Notifications },
    { path: '/settings/users', label: 'Users & privacy', page: Users },
    { path: '/settings/mcp', label: 'MCP', page: MCP },
    { path: '/settings/logs', label: 'Logs & audit', page: Logs },
  ];
  // Pages reached from a tab's page rather than a tab of their own.
  const subpages = [{ path: '/settings/library/add', label: 'Add a pack', page: AddPack, tab: '/settings/library' }];
  const live = {
    initial: ['Offline', 'Live updates not connected'],
    pending: ['Connecting…', 'Live updates connecting'],
    success: ['Live', 'Live updates connected'],
    failure: ['Offline', 'Live updates reconnecting'],
  };
  const [liveLabel, liveTitle] = $derived(live[admin.stream.status]);
  const path = $derived(route.path.replace(/\/$/, '') || '/settings');
  const subpage = $derived(subpages.find((p) => p.path === path));
  const current = $derived(subpage ?? tabs.find((t) => t.path === path));
  const tab = $derived(subpage?.tab ?? path);

  $effect(() => {
    loadStatus();
    loadSettings();
    return connect();
  });
</script>

<svelte:head><title>{current?.label ?? 'Settings'} – Settings – Lorehouse</title></svelte:head>

<div class="page">
  <div class="title">
    <h1>Settings</h1>
    <span class={['live', { on: admin.stream.status === 'success' }]} title={liveTitle}>{liveLabel}</span>
  </div>
  <nav class="tabs" aria-label="Settings">
    {#each tabs as t (t.path)}
      <a href={t.path} aria-current={tab === t.path ? 'page' : undefined}>{t.label}</a>
    {/each}
  </nav>
  {#if current}
    <current.page />
  {:else}
    <p>Page not found. <a href="/settings">Back to the dashboard</a></p>
  {/if}
</div>

<style>
  .page {
    max-width: 60rem;
    margin: 2rem auto 4rem;
    padding: 0 1.25rem;
  }

  .title {
    display: flex;
    align-items: center;
    gap: 0.8rem;
  }

  h1 {
    font-size: 1.6rem;
    margin: 0;
  }

  .live {
    font-size: 0.75rem;
    padding: 0.1rem 0.55rem;
    border-radius: 999px;
    border: 1px solid var(--border);
    color: var(--muted);
  }

  .live.on {
    color: #2e7d32;
    border-color: currentColor;
  }

  .tabs {
    display: flex;
    flex-wrap: wrap;
    gap: 0.2rem;
    margin: 1rem 0 1.5rem;
    border-bottom: 1px solid var(--border);
  }

  .tabs a {
    padding: 0.5rem 0.8rem;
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

  .page :global(section) {
    margin-bottom: 2rem;
  }

  .page :global(h2) {
    font-size: 1.1rem;
    margin: 0 0 0.6rem;
  }

  .page :global(.card) {
    padding: 1rem 1.2rem;
    border: 1px solid var(--border);
    border-radius: 0.7rem;
    background: var(--card);
  }

  .page :global(.grid) {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(14rem, 1fr));
    gap: 1rem;
  }

  .page :global(.form) {
    display: grid;
    gap: 0.9rem;
    max-width: 36rem;
  }

  .page :global(.form label) {
    display: grid;
    gap: 0.25rem;
    font-weight: 500;
  }

  .page :global(.form .hint) {
    font-weight: 400;
    font-size: 0.85rem;
    color: var(--muted);
  }

  .page :global(.form input:not([type='checkbox'])) {
    padding: 0.45rem 0.7rem;
    border-radius: 0.5rem;
    border: 1px solid var(--border);
    background: var(--card);
  }

  .page :global(.row) {
    display: flex;
    gap: 0.6rem;
    flex-wrap: wrap;
    align-items: center;
  }

  .page :global(table) {
    width: 100%;
    border-collapse: collapse;
    font-size: 0.9rem;
  }

  .page :global(th),
  .page :global(td) {
    text-align: left;
    padding: 0.45rem 0.5rem;
    border-bottom: 1px solid var(--border);
    vertical-align: top;
  }

  .page :global(th) {
    color: var(--muted);
    font-weight: 500;
  }

  .page :global(.badge) {
    display: inline-block;
    font-size: 0.75rem;
    padding: 0.05rem 0.5rem;
    border-radius: 999px;
    border: 1px solid var(--border);
    color: var(--muted);
  }

  .page :global(.badge.good) {
    color: #2e7d32;
    border-color: currentColor;
  }

  .page :global(.badge.bad) {
    color: var(--danger);
    border-color: currentColor;
  }

  .page :global(progress) {
    width: 100%;
    height: 0.6rem;
    accent-color: var(--accent);
  }
</style>
