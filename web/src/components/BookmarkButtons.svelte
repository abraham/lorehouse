<script lang="ts">
  import { request } from '../lib/api';
  import { packName } from '../lib/collections.svelte';
  import { Action, Remote } from '../lib/remote.svelte';
  import { send } from '../lib/session.svelte';
  import type { Article, Bookmark } from '../lib/types';

  type Marks = { bookmarks: Bookmark | null; reading: Bookmark | null };

  // article is null while the next one loads, so the buttons never show (or
  // act on) another article's bookmarks.
  let { article, error = $bindable('') }: { article: Article | null; error?: string } = $props();
  const marks = new Remote<Marks>();
  const saving = new Action();
  // Until the check answers, whether a click would add or remove isn't known.
  const disabled = $derived(!marks.data || saving.pending);

  $effect(() => {
    if (!article) return;
    check(article);
    return () => {
      marks.reset();
      saving.reset();
    };
  });

  $effect(() => {
    error = marks.error
      ? `Couldn’t check this article’s bookmarks: ${marks.error.message}`
      : (saving.error?.message ?? '');
  });

  const check = (a: Article) =>
    marks.run((signal) =>
      request<Marks>(`/api/me/bookmarks/check?${new URLSearchParams({ collection: a.collection, path: a.path })}`, {
        cache: 'no-store',
        signal,
      }),
    );

  function toggle(a: Article, list: keyof Marks) {
    return saving.perform(async () => {
      const existing = marks.data?.[list];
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
      if (article === a) marks.update((m) => ({ ...m, [list]: next }));
    });
  }
</script>

<button
  class={['chip', { on: !!marks.data?.bookmarks }]}
  aria-pressed={!!marks.data?.bookmarks}
  onclick={() => article && toggle(article, 'bookmarks')}
  {disabled}
>
  {marks.data?.bookmarks ? '★ Bookmarked' : '☆ Bookmark'}
</button>
<button
  class={['chip', { on: !!marks.data?.reading }]}
  aria-pressed={!!marks.data?.reading}
  onclick={() => article && toggle(article, 'reading')}
  {disabled}
>
  {marks.data?.reading ? '✓ On reading list' : '+ Read later'}
</button>
{#if marks.error}
  <button class="chip" onclick={() => article && check(article)}>Check again</button>
{/if}
