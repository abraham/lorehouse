<script lang="ts">
  import { library, packsByLanguage } from '../lib/packs.svelte';

  let {
    value = $bindable(''),
    label = 'Pack',
    all = '',
    showLabel = false,
  }: { value?: string; label?: string; all?: string; showLabel?: boolean } = $props();
</script>

<label class="picker">
  <span class={{ 'visually-hidden': !showLabel }}>{label}</span>
  <select bind:value>
    {#if all}<option value="">{all}</option>{/if}
    {#if !library.data}
      <option disabled>{library.error ? 'Couldn’t load the packs' : 'Loading…'}</option>
    {/if}
    {#each packsByLanguage() as [language, packs] (language)}
      <optgroup label={language}>
        {#each packs as p (p.pack)}
          <option value={p.pack}>{p.title}{p.flavour ? ` (${p.flavour})` : ''}</option>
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
