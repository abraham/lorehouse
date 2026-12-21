<script lang="ts">
  import { request } from '../lib/api';
  import { packName } from '../lib/collections.svelte';
  import { send } from '../lib/session.svelte';
  import type { Article, Bookmark } from '../lib/types';

  type Marks = { bookmarks: Bookmark | null; reading: Bookmark | null };

  // article is null while the next one loads, so the buttons never show (or
  // act on) another article's bookmarks.
  let { article, error = $bindable('') }: { article: Article | null; error?: string } = $props();
  let marks = $state<Marks>({ bookmarks: null, reading: null });
  let busy = $state(false);

  $effect(() => {
    const a = article;
    marks = { bookmarks: null, reading: null };
    error = '';
    if (!a) return;
    const ctl = new AbortController();
    request<Marks>(`/api/me/bookmarks/check?${new URLSearchParams({ collection: a.collection, path: a.path })}`, {
      cache: 'no-store',
      signal: ctl.signal,
    })
      .then((m) => {
        if (!ctl.signal.aborted) marks = m;
      })
      .catch((err) => {
        if (!ctl.signal.aborted)
          error = `Couldn’t check this article’s bookmarks: ${err instanceof Error ? err.message : String(err)}`;
      });
    return () => ctl.abort();
  });

  async function toggle(list: keyof Marks) {
    const a = article;
    if (!a || busy) return;
    error = '';
    busy = true;
    try {
      const existing = marks[list];
      // A bookmark is only ever deleted when it is this article's.
      if (existing && (existing.path !== a.path || existing.collection !== packName(a.version)))
        throw new Error('Reload and try again.');
      let next: Bookmark | null = null;
      if (existing) await send('DELETE', `/api/me/bookmarks/${existing.id}`);
      else
        next = await send<Bookmark>('POST', '/api/me/bookmarks', {
          collection: a.version,
          path: a.path,
          title: a.title,
          list,
        });
      if (article === a) marks[list] = next;
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    } finally {
      busy = false;
    }
  }
</script>

<button
  class={['chip', { on: !!marks.bookmarks }]}
  aria-pressed={!!marks.bookmarks}
  onclick={() => toggle('bookmarks')}
  disabled={busy || !article}
>
  {marks.bookmarks ? '★ Bookmarked' : '☆ Bookmark'}
</button>
<button
  class={['chip', { on: !!marks.reading }]}
  aria-pressed={!!marks.reading}
  onclick={() => toggle('reading')}
  disabled={busy || !article}
>
  {marks.reading ? '✓ On reading list' : '+ Read later'}
</button>
