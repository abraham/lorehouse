<script lang="ts">
  import { collectionName, collectionsByLanguage, library } from '../lib/collections.svelte';

  let {
    value = $bindable(''),
    label = 'Collection',
    all = '',
    showLabel = false,
  }: { value?: string; label?: string; all?: string; showLabel?: boolean } = $props();
</script>

<label class="picker">
  <span class={{ 'visually-hidden': !showLabel }}>{label}</span>
  <select bind:value>
    {#if all}<option value="">{all}</option>{/if}
    {#if !library.data}
      <option disabled>{library.error ? 'Couldn’t load the collections' : 'Loading…'}</option>
    {/if}
    {#each collectionsByLanguage() as [language, collections] (language)}
      <optgroup label={language}>
        {#each collections as b (b.collection)}
          <option value={collectionName(b)}>{b.title}{b.flavour ? ` (${b.flavour})` : ''}</option>
        {/each}
      </optgroup>
    {/each}
  </select>
</label>

<style>
  /* The select fills the label, so in a row of controls it's as tall as the
     buttons beside it (a select ignores line-height, so padding can't match). */
  .picker {
    display: flex;
    gap: 0.8rem;
    max-width: 100%;
  }

  span {
    align-self: center;
  }

  select {
    max-width: 100%;
  }
</style>
