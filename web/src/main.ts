import { mount } from 'svelte';
import './app.css';
import App from './App.svelte';
import { loadCollections } from './lib/collections.svelte';
import { loadServerPrefs } from './lib/prefs.svelte';
import { loadSession } from './lib/session.svelte';

// Started before the first render, once per page load.
loadSession().then(loadServerPrefs);
loadCollections();

const app = mount(App, {
  target: document.getElementById('app')!,
});

export default app;
