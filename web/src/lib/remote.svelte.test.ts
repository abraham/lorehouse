import { describe, expect, test } from 'vitest';
import { Action, Remote } from './remote.svelte';

/** A request the test answers later. */
function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason: unknown) => void;
  const promise = new Promise<T>((res, rej) => ([resolve, reject] = [res, rej]));
  return { promise, resolve, reject };
}

describe('Remote', () => {
  test('goes from initial through pending to success or failure', async () => {
    const remote = new Remote<number>();
    expect(remote.status).toBe('initial');
    const answer = deferred<number>();
    const running = remote.run(() => answer.promise);
    expect(remote.status).toBe('pending');
    answer.resolve(1);
    expect(await running).toBe(true);
    expect(remote.current).toEqual({ status: 'success', data: 1 });
    expect(await remote.run(() => Promise.reject('offline'))).toBe(false);
    expect(remote.error).toEqual(new Error('offline'));
  });

  test.each([
    ['always', 1, 1],
    ['pending', 1, undefined],
    ['never', undefined, undefined],
  ] as const)('keep: %s', async (keep, whilePending, afterFailure) => {
    const remote = new Remote<number>();
    remote.set(1);
    const answer = deferred<number>();
    const running = remote.run(() => answer.promise, { keep });
    expect(remote.data).toBe(whilePending);
    answer.reject(new Error('down'));
    await running;
    expect(remote.data).toBe(afterFailure);
  });

  test('a newer request cancels the older, whose answer or failure is dropped', async () => {
    const remote = new Remote<string>();
    const [slow, failing] = [deferred<string>(), deferred<string>()];
    let signal!: AbortSignal;
    const first = remote.run((s) => ((signal = s), slow.promise));
    const second = remote.run(() => failing.promise);
    expect(signal.aborted).toBe(true);
    await remote.run(async () => 'newest');
    slow.resolve('late');
    failing.reject(new Error('late'));
    expect(await Promise.all([first, second])).toEqual([false, false]);
    expect(remote.current).toEqual({ status: 'success', data: 'newest' });
  });

  test('update changes the data and leaves a request in flight alone', async () => {
    const remote = new Remote<number[]>();
    remote.update((d) => [...d, 0]);
    expect(remote.status).toBe('initial');
    remote.set([1]);
    const answer = deferred<number[]>();
    const running = remote.run(() => answer.promise);
    remote.update((d) => [...d, 2]);
    expect(remote.current).toEqual({ status: 'pending', data: [1, 2] });
    answer.reject(new Error('down'));
    await running;
    expect(remote.data).toEqual([1, 2]);
  });

  test('cancel goes back to before the request', () => {
    const remote = new Remote<number>();
    remote.run(() => new Promise(() => {}));
    remote.cancel();
    expect(remote.status).toBe('initial');
    remote.set(1);
    remote.run(() => new Promise(() => {}));
    remote.cancel();
    expect(remote.current).toEqual({ status: 'success', data: 1 });
  });
});

describe('Action', () => {
  test('ends with a notice, which can depend on the result', async () => {
    const action = new Action();
    await action.perform(async () => 3, 'Saved.');
    expect(action.data).toBe('Saved.');
    await action.perform(
      async () => 3,
      (n) => `Removed ${n}.`,
    );
    expect(action.data).toBe('Removed 3.');
  });

  test('ignores a second go while the first is pending', async () => {
    const action = new Action();
    const answer = deferred<void>();
    const first = action.perform(() => answer.promise);
    let sent = false;
    expect(await action.perform(async () => (sent = true))).toBe(false);
    expect(sent).toBe(false);
    answer.resolve();
    expect(await first).toBe(true);
  });
});
