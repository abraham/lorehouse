import type { AdminCollection, Settings, Status } from '../routes/settings/state.svelte';
import type { Article, Collection, Bookmark, HistoryEntry, Me } from '../lib/types';

export const collectionFixture = (over: Partial<Collection> = {}): Collection => ({
  id: 'id-knots',
  collection: 'knots_en_all_2026-10',
  alias: 'knots_en_all',
  name: 'knots_en_all',
  title: 'Knots',
  language: 'eng',
  date: '2026-10-01',
  article_count: 100,
  media_count: 10,
  size_bytes: 1_000_000,
  latest: true,
  title_index: true,
  ...over,
});

export const articleFixture = (over: Partial<Article> = {}): Article => ({
  collection: 'knots_en_all',
  version: 'knots_en_all_2026-10',
  path: 'Bowline',
  url: '/wiki/knots_en_all/Bowline',
  title: 'Bowline',
  lead: 'A knot.',
  toc: [{ id: 'History', title: 'History', level: 2 }],
  html: '<p>A knot.</p><h2 id="History">History</h2><p>Old.</p>',
  ...over,
});

export const meFixture = (over: Partial<Me> = {}): Me => ({
  id: 1,
  email: 'ada@example.com',
  name: 'Ada',
  is_admin: false,
  admin_fresh: false,
  history_paused: false,
  csrf_token: 'csrf-1',
  ...over,
});

export const bookmarkFixture = (over: Partial<Bookmark> = {}): Bookmark => ({
  id: 1,
  collection: 'knots_en_all',
  path: 'Bowline',
  title: 'Bowline',
  version: 'knots_en_all_2026-10',
  list: 'bookmarks',
  note: '',
  read_at: null,
  created_at: 1_790_000_000,
  availability: 'current',
  url: '/wiki/knots_en_all/Bowline',
  ...over,
});

export const historyFixture = (over: Partial<HistoryEntry> = {}): HistoryEntry => ({
  id: 1,
  collection: 'knots_en_all',
  version: 'knots_en_all_2026-10',
  path: 'Bowline',
  title: 'Bowline',
  viewed_at: 1_790_000_000,
  url: '/wiki/knots_en_all/Bowline',
  ...over,
});

export const adminCollectionFixture = (over: Partial<AdminCollection> = {}): AdminCollection => ({
  collection: 'knots_en_all_2026-10',
  file: 'knots_en_all_2026-10.zim',
  alias: 'knots_en_all',
  name: 'knots_en_all',
  title: 'Knots',
  language: 'eng',
  flavour: '',
  date: '2026-10-01',
  size_bytes: 1_000_000,
  article_count: 100,
  latest: true,
  pinned: false,
  configured: true,
  index: 'ready',
  ...over,
});

export const settingsFixture = (over: Partial<Settings> = {}): Settings => ({
  packs: [{ name: 'knots_en_all', flavour: '' }],
  keep: 2,
  schedule: '0 4 * * *',
  catalog: 'https://library.kiwix.org/catalog/v2',
  min_free_gb: 5,
  bandwidth_limit_mbps: 0,
  quiet_hours: '',
  notify: { ntfy: '', webhook: '', healthchecks: '' },
  mcp: { enabled: true, rate_per_min: 60, concurrency_per_ip: 4 },
  users: { history_retention_days: 90, inactive_user_days: 0 },
  ...over,
});

export const statusFixture = (over: Partial<Status> = {}): Status => ({
  runs: [],
  collections: [adminCollectionFixture()],
  users: { users: 2, bookmarks: 3, history: 4 },
  disk: { free_bytes: 50e9, total_bytes: 100e9 },
  ...over,
});
