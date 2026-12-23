<script lang="ts">
  // Search-as-you-type: suggestions from the title index, ↑↓ to choose,
  // Enter to open one or to search, Escape to close.
  import { content } from '../lib/api';
  import { Remote } from '../lib/remote.svelte';
  import { navigate } from '../lib/router.svelte';
  import type { Suggestion } from '../lib/types';

  let {
    value = '',
    collection = '',
    large = false,
    autofocus = false,
  }: { value?: string; collection?: string; large?: boolean; autofocus?: boolean } = $props();

  let q = $derived(value); // the typed text until value changes
  const suggestions = new Remote<Suggestion[]>();
  const items = $derived(suggestions.data ?? []);
  let active = $state(-1);
  let open = $state(false);
  const expanded = $derived(open && items.length > 0);
  let input: HTMLInputElement;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let closing: ReturnType<typeof setTimeout> | undefined;
  const id = $props.id();

  $effect(() => {
    if (autofocus) input.focus();
  });

  // Closing the box drops the suggestions it was waiting for.
  $effect(() => cancel);

  function onInput() {
    clearTimeout(timer);
    suggestions.cancel();
    active = -1;
    if (!q.trim()) {
      suggestions.reset();
      open = false;
      return;
    }
    const text = q;
    timer = setTimeout(async () => {
      await suggestions.run((signal) => content.suggest(text, collection || undefined, 8, signal), { keep: 'pending' });
      open = document.activeElement === input;
    }, 60);
  }

  function cancel() {
    clearTimeout(timer);
    clearTimeout(closing);
    suggestions.cancel();
  }

  function onFocus() {
    clearTimeout(closing); // back before the list closed: keep it
    open = true;
  }

  function go(to: string) {
    cancel(); // a late answer must not reopen the list over the next page
    open = false;
    suggestions.reset();
    input.blur();
    navigate(to);
  }

  function submit(event: SubmitEvent) {
    event.preventDefault();
    if (active >= 0 && items[active]) return go(items[active].url);
    if (q.trim()) go(`/search?${new URLSearchParams(collection ? { q, collection } : { q })}`);
  }

  function onKeydown(event: KeyboardEvent) {
    if (event.key === 'ArrowDown' && items.length) {
      event.preventDefault();
      open = true;
      active = (active + 1) % items.length;
    } else if (event.key === 'ArrowUp' && items.length) {
      event.preventDefault();
      active = active <= 0 ? items.length - 1 : active - 1;
    } else if (event.key === 'Escape') {
      open = false;
      active = -1;
    }
  }

  // "/" focuses the search box from anywhere, unless typing elsewhere.
  function onGlobalKey(event: KeyboardEvent) {
    const t = event.target as HTMLElement;
    if (
      event.key !== '/' ||
      event.metaKey ||
      event.ctrlKey ||
      t.isContentEditable ||
      /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName)
    )
      return;
    event.preventDefault();
    input.focus();
    input.select();
  }
</script>

<svelte:window onkeydown={onGlobalKey} />

<form role="search" class={{ large }} onsubmit={submit}>
  <input
    bind:this={input}
    bind:value={q}
    oninput={onInput}
    onkeydown={onKeydown}
    onfocus={onFocus}
    onblur={() => (closing = setTimeout(() => (open = false), 150))}
    type="search"
    name="q"
    placeholder="Search"
    aria-label="Search"
    autocomplete="off"
    spellcheck="false"
    role="combobox"
    aria-expanded={expanded}
    aria-busy={suggestions.pending}
    aria-controls={id}
    aria-autocomplete="list"
    aria-activedescendant={active >= 0 ? `${id}-${active}` : undefined}
  />
  {#if expanded}
    <ul class="suggestions" role="listbox" {id}>
      {#each items as s, i (s.collection + s.path)}
        <!-- Options hold no links: the input keeps focus and handles the keys (↑↓, Enter). -->
        <!-- svelte-ignore a11y_click_events_have_key_events -->
        <li
          id="{id}-{i}"
          role="option"
          aria-selected={i === active}
          class={{ active: i === active }}
          onmousedown={(e) => e.preventDefault()}
          onclick={() => go(s.url)}
        >
          <span class="title">{s.title}</span>
          {#if s.redirect_from}<span class="via">{s.redirect_from}</span>{/if}
        </li>
      {/each}
    </ul>
  {:else if open && suggestions.error}
    <!-- Searching works without them, so this doesn't get in the way. -->
    <p class="suggestions failed" role="status">Couldn’t load suggestions. Press Enter to search.</p>
  {/if}
</form>

<style>
  form {
    position: relative;
    width: 100%;
  }

  input {
    width: 100%;
    font: inherit;
    padding: 0.5rem 0.9rem;
    border-radius: 0.6rem;
    border: 1px solid var(--border);
    background: var(--card);
    color: inherit;
  }

  .large input {
    font-size: 1.25rem;
    padding: 0.85rem 1.2rem;
    border-radius: 0.9rem;
    box-shadow: 0 1px 3px var(--shadow);
  }

  input:focus {
    outline: 2px solid var(--accent);
    outline-offset: 1px;
  }

  .suggestions {
    position: absolute;
    z-index: 20;
    left: 0;
    right: 0;
    margin: 0.3rem 0 0;
    padding: 0.3rem;
    list-style: none;
    background: var(--card);
    border: 1px solid var(--border);
    border-radius: 0.6rem;
    box-shadow: 0 8px 24px var(--shadow);
  }

  .failed {
    padding: 0.6rem 0.9rem;
    color: var(--muted);
    font-size: 0.9rem;
  }

  [role='option'] {
    display: flex;
    gap: 0.6rem;
    align-items: baseline;
    padding: 0.45rem 0.7rem;
    border-radius: 0.4rem;
    color: var(--fg);
    cursor: pointer;
  }

  [role='option'].active,
  [role='option']:hover {
    background: var(--hover);
  }

  .via {
    color: var(--muted);
    font-size: 0.85em;
  }

  .via::before {
    content: '← ';
  }
</style>
