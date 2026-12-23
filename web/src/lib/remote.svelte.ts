import { untrack } from 'svelte';

/** Everything asynchronous is in one of these states. While a request is
 * pending, and after it fails, data is what an earlier one got, if anything. */
export type RemoteData<T> =
  | { status: 'initial' }
  | { status: 'pending'; data?: T }
  | { status: 'success'; data: T }
  | { status: 'failure'; error: Error; data?: T };

/** What a new request does with the data already there:
 * - always: keep it, even if the request fails (a refresh, or the next page)
 * - pending: keep it until the answer, good or bad (another query)
 * - never: drop it at once */
type Keep = 'always' | 'pending' | 'never';

/** A RemoteData and the requests that move it between its states. Only the
 * latest request counts: starting one cancels the one before. */
export class Remote<T> {
  current = $state<RemoteData<T>>({ status: 'initial' });
  // Derived, so what shows the data isn't run again when only the status changes.
  readonly status = $derived(this.current.status);
  readonly pending = $derived(this.current.status === 'pending');
  readonly data: T | undefined = $derived('data' in this.current ? this.current.data : undefined);
  readonly error: Error | undefined = $derived(this.current.status === 'failure' ? this.current.error : undefined);
  #latest: AbortController | undefined;

  /** Runs a request and resolves to whether it succeeded. It never rejects:
   * a failure becomes the state. */
  async run(fetcher: (signal: AbortSignal) => Promise<T>, { keep = 'always' }: { keep?: Keep } = {}): Promise<boolean> {
    this.#latest?.abort();
    const { signal } = (this.#latest = new AbortController());
    this.current = { status: 'pending', data: keep === 'never' ? undefined : untrack(() => this.data) };
    try {
      const data = await fetcher(signal);
      if (signal.aborted) return false;
      this.current = { status: 'success', data };
      return true;
    } catch (err) {
      if (signal.aborted) return false;
      const error = err instanceof Error ? err : new Error(String(err));
      this.current = { status: 'failure', error, data: keep === 'always' ? this.data : undefined };
      return false;
    }
  }

  /** Succeeds without a request, as when a write answers with the new data. */
  set(data: T) {
    this.#latest?.abort();
    this.current = { status: 'success', data };
  }

  /** Changes the data, if there is any, leaving a request in flight alone. */
  update(change: (data: T) => T) {
    if (this.current.status !== 'initial' && this.current.data !== undefined)
      this.current.data = change(this.current.data);
  }

  /** Fails without a request. */
  fail(error: Error) {
    this.#latest?.abort();
    this.current = { status: 'failure', error };
  }

  /** Cancels the request in flight, as if it was never made. */
  cancel() {
    this.#latest?.abort();
    if (this.current.status !== 'pending') return;
    const { data } = this.current;
    this.current = data === undefined ? { status: 'initial' } : { status: 'success', data };
  }

  /** Cancels the request in flight and forgets the data. */
  reset() {
    this.#latest?.abort();
    this.current = { status: 'initial' };
  }
}

/** A write the user asked for. Its data is the notice to show once it's done. */
export class Action extends Remote<string> {
  /** Runs fn unless the last one is still pending, so a second click can't send it twice. */
  async perform<R>(fn: () => Promise<R>, done: string | ((result: R) => string) = ''): Promise<boolean> {
    if (this.pending) return false;
    return this.run(async () => {
      const result = await fn();
      return typeof done === 'string' ? done : done(result);
    });
  }
}
