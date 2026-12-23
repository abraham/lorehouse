// State shared by the Settings pages: the dashboard status, the settings
// document, and live events from /api/admin/events.
import { ApiError, request } from '../../lib/api';
import { page } from '../../lib/location';
import { send } from '../../lib/session.svelte';

export type PackStatus = {
  pack?: string;
  file?: string;
  phase?: string;
  done?: number;
  total?: number;
  bytes_per_sec?: number;
  eta_seconds?: number;
  paused?: boolean;
};

export type UpdaterStatus = PackStatus & {
  running: boolean;
  trigger?: string;
  started_at?: string;
  active?: PackStatus[];
  next_run?: string;
};

export type PackResult = {
  pack: string;
  file?: string;
  outcome: string;
  bytes?: number;
  pruned?: string[];
  error?: string;
};

export type Run = {
  id: number;
  trigger: string;
  started_at: string;
  finished_at?: string;
  status: string;
  bytes: number;
  error?: string;
  detail: { packs?: PackResult[] } | null;
};

export type AdminCollection = {
  collection: string;
  file: string;
  alias: string;
  name: string;
  title: string;
  language: string;
  flavour: string;
  date: string;
  size_bytes: number;
  article_count: number;
  latest: boolean;
  pinned: boolean;
  configured: boolean;
  index: 'ready' | 'building' | 'missing';
  index_progress?: number;
};

export type Status = {
  updater?: UpdaterStatus;
  runs: Run[];
  collections: AdminCollection[];
  users: { users: number; bookmarks: number; history: number };
  disk: { free_bytes?: number; total_bytes?: number };
};

export type Pack = { name: string; flavour: string };

export type Settings = {
  packs: Pack[];
  keep: number;
  schedule: string;
  catalog: string;
  min_free_gb: number;
  bandwidth_limit_mbps: number;
  quiet_hours: string;
  notify: { ntfy: string; webhook: string; healthchecks: string };
  mcp: { enabled: boolean; rate_per_min: number; concurrency_per_ip: number };
  users: { history_retention_days: number; inactive_user_days: number };
};

export type LogRecord = { time: string; level: string; msg: string; attrs?: Record<string, unknown> };

export const admin = $state<{
  status: Status | null;
  settings: Settings | null;
  index: { collection: string; progress: number };
  logs: LogRecord[];
  auditVersion: number;
  live: boolean;
  error: string;
}>({
  status: null,
  settings: null,
  index: { collection: '', progress: 0 },
  logs: [],
  auditVersion: 0,
  live: false,
  error: '',
});

// An admin whose sign-in is over 12 hours old has to sign in again.
export async function adminRequest<T>(url: string, init?: RequestInit): Promise<T> {
  try {
    return await request<T>(url, { cache: 'no-store', ...init });
  } catch (err) {
    if (err instanceof ApiError && err.status === 401)
      page.assign('/auth/login?step_up=1&rd=' + encodeURIComponent(location.pathname + location.search));
    throw err;
  }
}

let statusSeq = 0;

/** Refetches the dashboard status. Only the latest request's answer is used,
 * so an older, slower one can't bring back a finished run as "running". */
export async function loadStatus() {
  const seq = ++statusSeq;
  try {
    const status = await adminRequest<Status>('/api/admin/status');
    if (seq !== statusSeq) return;
    admin.status = status;
    admin.error = '';
  } catch (err) {
    if (seq === statusSeq) admin.error = err instanceof Error ? err.message : String(err);
  }
}

export async function loadSettings() {
  try {
    admin.settings = await adminRequest<Settings>('/api/admin/settings');
  } catch (err) {
    admin.error = err instanceof Error ? err.message : String(err);
  }
}

export async function loadLogs() {
  admin.logs = (await adminRequest<{ records: LogRecord[] }>('/api/admin/logs')).records;
}

/** Saves part of the settings; the server merges it over the rest. */
export async function saveSettings(patch: Partial<Settings>): Promise<void> {
  admin.settings = await send<Settings>('PUT', '/api/admin/settings', patch);
}

let source: EventSource | undefined;
let users = 0;
let retry: ReturnType<typeof setTimeout> | undefined;

/** Connects to the event stream while any Settings page is open. */
export function connect(): () => void {
  users++;
  if (!source) open();
  return () => {
    if (--users === 0) {
      clearTimeout(retry);
      source?.close();
      source = undefined;
      admin.live = false;
    }
  };
}

/** An event's JSON data, or undefined (and skipped) if it isn't JSON. */
function data<T>(event: Event): T | undefined {
  try {
    return JSON.parse((event as MessageEvent).data) as T;
  } catch {
    return undefined;
  }
}

function open() {
  const es = new EventSource('/api/admin/events');
  source = es;
  es.onopen = () => (admin.live = true);
  es.onerror = () => {
    admin.live = false;
    // The server ends streams every few minutes and when the session stops
    // being a fresh admin's. Recheck: a 401 sends the admin to sign in again.
    loadStatus();
    if (es.readyState === EventSource.CLOSED && users > 0) {
      // The reconnect was refused (not 200): the browser won't retry by itself.
      retry = setTimeout(() => source === es && open(), 5000);
    }
  };
  es.addEventListener('progress', (e) => {
    const p = data<{ updater?: UpdaterStatus; index?: { collection: string; progress: number } }>(e);
    if (!p) return;
    if (admin.status && p.updater) admin.status.updater = p.updater;
    if (p.index) admin.index = p.index;
  });
  for (const type of ['run', 'library', 'reset']) es.addEventListener(type, () => loadStatus());
  es.addEventListener('log', (e) => {
    const record = data<LogRecord>(e);
    if (record) admin.logs = [...admin.logs.slice(-999), record];
  });
  es.addEventListener('audit', () => admin.auditVersion++);
}

export { formatBytes as bytes } from '../../lib/api';

export function duration(seconds: number | undefined): string {
  if (!seconds || !isFinite(seconds)) return '';
  const h = Math.floor(seconds / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  return h ? `${h} h ${m} min` : m ? `${m} min` : `${Math.round(seconds)} s`;
}

export function when(iso: string | undefined): string {
  if (!iso) return '';
  return new Date(iso).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' });
}
