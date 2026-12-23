<script lang="ts">
  import { dismissible } from '../lib/dismiss';
  import { prefs, prefsSync, savePrefs } from '../lib/prefs.svelte';
  import type { Preferences } from '../lib/types';

  const id = $props.id();
</script>

<details class="display" {@attach dismissible}>
  <summary class="chip" aria-label="Display settings">Aa</summary>
  <div class="panel">
    <label>
      Theme
      <select bind:value={() => prefs.theme, (theme: Preferences['theme']) => savePrefs({ theme })}>
        <option value="system">System</option>
        <option value="light">Light</option>
        <option value="dark">Dark</option>
      </select>
    </label>
    <!-- A group, not a label: a label would pass clicks on its text to the first button. -->
    <div class="field" role="group" aria-labelledby="{id}-size">
      <span id="{id}-size">Text size</span>
      <span class="stepper">
        <button onclick={() => savePrefs({ font_size: Math.max(14, prefs.font_size - 1) })} aria-label="Smaller text">
          −
        </button>
        {prefs.font_size}
        <button onclick={() => savePrefs({ font_size: Math.min(24, prefs.font_size + 1) })} aria-label="Larger text">
          +
        </button>
      </span>
    </div>
    <label>
      Width
      <select bind:value={() => prefs.width, (width: Preferences['width']) => savePrefs({ width })}>
        <option value="narrow">Narrow</option>
        <option value="normal">Normal</option>
        <option value="wide">Wide</option>
      </select>
    </label>
    {#if prefsSync.error}<p class="error" role="alert">Saved on this device only: syncing failed.</p>{/if}
  </div>
</details>

<style>
  .display {
    position: relative;
  }

  summary {
    list-style: none;
  }

  summary::-webkit-details-marker {
    display: none;
  }

  .panel {
    position: absolute;
    right: 0;
    z-index: 10;
    display: grid;
    gap: 0.6rem;
    min-width: 14rem;
    margin-top: 0.3rem;
    padding: 0.8rem;
    background: var(--card);
    border: 1px solid var(--border);
    border-radius: 0.6rem;
    box-shadow: 0 8px 24px var(--shadow);
    color: var(--fg);
  }

  label,
  .field {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 0.6rem;
  }

  .stepper button {
    width: 1.8rem;
    padding: 0.1rem;
  }
</style>
