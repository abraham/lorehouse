<script lang="ts">
  import { bookName, booksByLanguage } from '../lib/books.svelte';

  let { value = $bindable(''), label = 'Book', all = '' }: { value?: string; label?: string; all?: string } = $props();
</script>

<label class="picker">
  <span class="visually-hidden">{label}</span>
  <select bind:value>
    {#if all}<option value="">{all}</option>{/if}
    {#each booksByLanguage() as [language, books] (language)}
      <optgroup label={language}>
        {#each books as b (b.book)}
          <option value={bookName(b)}>{b.title}{b.flavour ? ` (${b.flavour})` : ''}</option>
        {/each}
      </optgroup>
    {/each}
  </select>
</label>

<style>
  select {
    font: inherit;
    padding: 0.4rem 0.6rem;
    border-radius: 0.5rem;
    border: 1px solid var(--border);
    background: var(--card);
    color: inherit;
    max-width: 100%;
  }
</style>
