import { mount } from 'svelte';
import './app.css';
import App from './App.svelte';
import { loadLibrary } from './lib/packs.svelte';
import { loadServerPrefs } from './lib/prefs.svelte';
import { loadSession } from './lib/session.svelte';

// Started before the first render, once per page load.
loadSession().then(loadServerPrefs);
loadLibrary();

const app = mount(App, {
  target: document.getElementById('app')!,
});

export default app;
