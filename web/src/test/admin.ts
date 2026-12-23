import { admin } from '../routes/settings/state.svelte';

/** Puts the Settings pages' shared state back to before anything loaded. */
export function resetAdmin() {
  admin.status.reset();
  admin.settings.reset();
  admin.logs.reset();
  admin.stream = { status: 'initial' };
  admin.index = { collection: '', progress: 0 };
  admin.auditVersion = 0;
}
