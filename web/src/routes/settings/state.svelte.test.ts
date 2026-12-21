import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest';
import { page } from '../../lib/location';
import { navigate } from '../../lib/router.svelte';
import { session } from '../../lib/session.svelte';
import { json, mockFetch, pending } from '../../test/fetch';
import { meFixture, settingsFixture, statusFixture } from '../../test/fixtures';
import {
  admin,
  bytes,
  connect,
  duration,
  loadLogs,
  loadSettings,
  loadStatus,
  saveSettings,
  when,
  type LogRecord,
} from './state.svelte';

class FakeEventSource extends EventTarget {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSED = 2;
  static instances: FakeEventSource[] = [];
  readyState = FakeEventSource.CONNECTING;
  onopen: ((e: Event) => void) | null = null;
  onerror: ((e: Event) => void) | null = null;
  constructor(public url: string) {
    super();
    FakeEventSource.instances.push(this);
  }
  close() {
    this.readyState = FakeEventSource.CLOSED;
  }
  open() {
    this.readyState = FakeEventSource.OPEN;
    this.onopen?.(new Event('open'));
  }
  fail(closed: boolean) {
    this.readyState = closed ? FakeEventSource.CLOSED : FakeEventSource.CONNECTING;
    this.onerror?.(new Event('error'));
  }
  emit(type: string, data: unknown = {}) {
    this.dispatchEvent(new MessageEvent(type, { data: JSON.stringify(data) }));
  }
}

const status = 'GET /api/admin/status';

/** A response the test answers later. */
function deferred() {
  let answer!: (value: unknown) => void;
  const promise = new Promise((resolve) => (answer = resolve));
  return { promise, answer };
}

beforeEach(() => {
  Object.assign(admin, {
    status: null,
    settings: null,
    index: { collection: '', progress: 0 },
    logs: [],
    auditVersion: 0,
    live: false,
    error: '',
  });
});

describe('admin requests', () => {
  test('loadStatus fills in the status, uncached, and clears an earlier error', async () => {
    const f = mockFetch({ [status]: statusFixture() });
    admin.error = 'old';
    await loadStatus();
    expect(admin.status).toEqual(statusFixture());
    expect(admin.error).toBe('');
    expect(f.fn.mock.calls[0][1]).toMatchObject({ cache: 'no-store' });
  });

  test('loadStatus reports a failure', async () => {
    mockFetch({ [status]: json({ error: 'down' }, 503) });
    await loadStatus();
    expect(admin.error).toBe('down');
    expect(admin.status).toBeNull();
  });

  test('loadStatus reports a failure that isn’t an Error', async () => {
    mockFetch({
      [status]: () => {
        throw 'offline';
      },
    });
    await loadStatus();
    expect(admin.error).toBe('offline');
  });

  test('only the latest status answer is used', async () => {
    const answers = [deferred(), deferred(), deferred(), deferred()];
    let n = 0;
    mockFetch({ [status]: () => answers[n++].promise });
    const first = loadStatus();
    const second = loadStatus();
    // The older answer arrives first, while the newer is still out.
    answers[0].answer(statusFixture({ updater: { running: true } }));
    await first;
    expect(admin.status).toBeNull();
    answers[1].answer(statusFixture({ updater: { running: false } }));
    await second;
    expect(admin.status?.updater).toEqual({ running: false });

    // An older failure arriving last doesn't overwrite a newer success.
    const third = loadStatus();
    const fourth = loadStatus();
    answers[3].answer(statusFixture());
    await fourth;
    answers[2].answer(json({ error: 'late' }, 500));
    await third;
    expect(admin.error).toBe('');
    expect(admin.status).toEqual(statusFixture());
  });

  test('a 401 sends the admin to sign in again, back to this page', async () => {
    const assign = vi.spyOn(page, 'assign').mockImplementation(() => {});
    navigate('/settings/logs');
    mockFetch({ [status]: json({ error: 'sign in again' }, 401) });
    await loadStatus();
    expect(assign).toHaveBeenCalledWith('/auth/login?step_up=1&rd=%2Fsettings%2Flogs');
    expect(admin.error).toBe('sign in again');
  });

  test('the way back keeps the query', async () => {
    const assign = vi.spyOn(page, 'assign').mockImplementation(() => {});
    navigate('/settings/packs?q=wiki');
    mockFetch({ [status]: json({ error: 'sign in again' }, 401) });
    await loadStatus();
    expect(assign).toHaveBeenCalledWith('/auth/login?step_up=1&rd=%2Fsettings%2Fpacks%3Fq%3Dwiki');
  });

  test('other failures stay on the page', async () => {
    const assign = vi.spyOn(page, 'assign').mockImplementation(() => {});
    mockFetch({ 'GET /api/admin/settings': json({ error: 'forbidden' }, 403) });
    await loadSettings();
    expect(assign).not.toHaveBeenCalled();
    expect(admin.error).toBe('forbidden');
  });

  test('loadSettings fills in the settings', async () => {
    mockFetch({ 'GET /api/admin/settings': settingsFixture({ keep: 4 }) });
    await loadSettings();
    expect(admin.settings?.keep).toBe(4);
  });

  test('loadSettings reports a failure that isn’t an Error', async () => {
    mockFetch({
      'GET /api/admin/settings': () => {
        throw 'offline';
      },
    });
    await loadSettings();
    expect(admin.error).toBe('offline');
  });

  test('loadLogs fills in the records, and rejects on failure', async () => {
    const records: LogRecord[] = [{ time: '2026-12-01T10:00:00Z', level: 'INFO', msg: 'started' }];
    mockFetch({ 'GET /api/admin/logs': { records } });
    await loadLogs();
    expect(admin.logs).toEqual(records);
    mockFetch({ 'GET /api/admin/logs': json({ error: 'nope' }, 500) });
    await expect(loadLogs()).rejects.toThrow('nope');
    expect(admin.logs).toEqual(records);
  });

  test('saveSettings sends the patch with the CSRF token and keeps the server’s answer', async () => {
    session.me = meFixture({ is_admin: true });
    const saved = settingsFixture({ keep: 3 });
    const f = mockFetch({ 'PUT /api/admin/settings': saved });
    await saveSettings({ keep: 3 });
    const [call] = f.to('PUT', '/api/admin/settings');
    expect(call.body).toEqual({ keep: 3 });
    expect(call.headers['x-csrf-token']).toBe('csrf-1');
    expect(admin.settings).toEqual(saved);
  });

  test('saveSettings rejects on failure, keeping the settings', async () => {
    admin.settings = settingsFixture();
    mockFetch({ 'PUT /api/admin/settings': json({ error: 'bad cron' }, 400) });
    await expect(saveSettings({ schedule: 'x' })).rejects.toThrow('bad cron');
    expect(admin.settings).toEqual(settingsFixture());
  });
});

describe('live events', () => {
  let disconnects: (() => void)[] = [];

  /** Connects; the test or afterEach disconnects it once. */
  function connected() {
    const off = connect();
    let done = false;
    const once = () => {
      if (!done) off();
      done = true;
    };
    disconnects.push(once);
    return once;
  }

  beforeEach(() => {
    FakeEventSource.instances = [];
    vi.stubGlobal('EventSource', FakeEventSource);
  });

  afterEach(() => {
    disconnects.forEach((off) => off());
    disconnects = [];
  });

  test('one stream for all pages, closed when the last one leaves', async () => {
    const offA = connected();
    const offB = connected();
    expect(FakeEventSource.instances).toHaveLength(1);
    const [es] = FakeEventSource.instances;
    expect(es.url).toBe('/api/admin/events');
    es.open();
    expect(admin.live).toBe(true);
    offA();
    expect(es.readyState).toBe(FakeEventSource.OPEN);
    expect(admin.live).toBe(true);
    offB();
    expect(es.readyState).toBe(FakeEventSource.CLOSED);
    expect(admin.live).toBe(false);
    connected();
    expect(FakeEventSource.instances).toHaveLength(2);
  });

  test('an error rechecks the status and leaves reconnecting to the browser', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    const f = mockFetch({ [status]: statusFixture() });
    connected();
    const [es] = FakeEventSource.instances;
    es.open();
    es.fail(false);
    expect(admin.live).toBe(false);
    await expect.poll(() => admin.status).toEqual(statusFixture());
    expect(f.to('GET', '/api/admin/status')).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(FakeEventSource.instances).toHaveLength(1);
  });

  test('a refused reconnect retries after 5 seconds, once per burst of errors', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    mockFetch({ [status]: pending });
    connected();
    const [es] = FakeEventSource.instances;
    es.fail(true);
    es.fail(true);
    await vi.advanceTimersByTimeAsync(4_999);
    expect(FakeEventSource.instances).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(FakeEventSource.instances).toHaveLength(2);
    FakeEventSource.instances[1].open();
    expect(admin.live).toBe(true);
  });

  test('leaving cancels a pending retry', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    mockFetch({ [status]: pending });
    const off = connected();
    FakeEventSource.instances[0].fail(true);
    off();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(FakeEventSource.instances).toHaveLength(1);
  });

  test('an error after leaving doesn’t reconnect', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    mockFetch({ [status]: pending });
    const off = connected();
    const [es] = FakeEventSource.instances;
    off();
    es.fail(true);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(FakeEventSource.instances).toHaveLength(1);
  });

  test('progress updates the running update and the index build', () => {
    connected();
    const [es] = FakeEventSource.instances;
    // Without a status yet there's nothing to update.
    es.emit('progress', { updater: { running: true } });
    expect(admin.status).toBeNull();

    admin.status = statusFixture();
    es.emit('progress', { updater: { running: true, phase: 'download', done: 5, total: 10 } });
    expect(admin.status.updater).toEqual({ running: true, phase: 'download', done: 5, total: 10 });
    expect(admin.index).toEqual({ collection: '', progress: 0 });

    es.emit('progress', { index: { collection: 'knots', progress: 0.5 } });
    expect(admin.index).toEqual({ collection: 'knots', progress: 0.5 });
    expect(admin.status.updater?.done).toBe(5);
  });

  test.each(['run', 'library', 'reset'])('a %s event reloads the status', async (type) => {
    const f = mockFetch({ [status]: statusFixture() });
    connected();
    FakeEventSource.instances[0].emit(type);
    await expect.poll(() => admin.status).toEqual(statusFixture());
    expect(f.to('GET', '/api/admin/status')).toHaveLength(1);
  });

  test('log lines are appended, keeping the last thousand', () => {
    connected();
    const [es] = FakeEventSource.instances;
    admin.logs = Array.from({ length: 1000 }, (_, i) => ({ time: '', level: 'INFO', msg: `line ${i}` }));
    es.emit('log', { time: '2026-12-01T10:00:00Z', level: 'WARN', msg: 'new' });
    expect(admin.logs).toHaveLength(1000);
    expect(admin.logs[0].msg).toBe('line 1');
    expect(admin.logs.at(-1)).toEqual({ time: '2026-12-01T10:00:00Z', level: 'WARN', msg: 'new' });
  });

  test('events that aren’t JSON are skipped', () => {
    connected();
    const [es] = FakeEventSource.instances;
    admin.logs = [];
    admin.index = { collection: '', progress: 0 };
    es.dispatchEvent(new MessageEvent('log', { data: '{not json' }));
    es.dispatchEvent(new MessageEvent('progress', { data: '' }));
    expect(admin.logs).toEqual([]);
    expect(admin.index).toEqual({ collection: '', progress: 0 });
    es.emit('log', { time: '', level: 'INFO', msg: 'next' });
    expect(admin.logs).toHaveLength(1);
  });

  test('audit events bump the audit version', () => {
    connected();
    FakeEventSource.instances[0].emit('audit');
    FakeEventSource.instances[0].emit('audit');
    expect(admin.auditVersion).toBe(2);
  });
});

describe('formatting', () => {
  test('bytes', () => {
    expect(bytes(undefined)).toBe('0 B');
    expect(bytes(0)).toBe('0 B');
    expect(bytes(999)).toBe('999 B');
    expect(bytes(1500)).toBe('1.5 KB');
    expect(bytes(50e9)).toBe('50.0 GB');
    expect(bytes(2.5e15)).toBe('2500.0 TB');
  });

  test('duration', () => {
    expect(duration(undefined)).toBe('');
    expect(duration(0)).toBe('');
    expect(duration(Infinity)).toBe('');
    expect(duration(45.4)).toBe('45 s');
    expect(duration(125)).toBe('2 min');
    expect(duration(3725)).toBe('1 h 2 min');
    expect(duration(7200)).toBe('2 h 0 min');
  });

  test('when', () => {
    expect(when(undefined)).toBe('');
    expect(when('')).toBe('');
    const iso = '2026-12-01T10:30:00Z';
    expect(when(iso)).toBe(new Date(iso).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' }));
  });
});
