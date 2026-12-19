import { defineConfig, devices } from '@playwright/test';

// Browser smoke tests against a running image: scripts/e2e.sh starts it with
// the knots ZIM and the fake OIDC provider, then runs `npm run test:e2e`.
export default defineConfig({
  testDir: 'e2e',
  fullyParallel: false,
  workers: 1,
  retries: process.env.CI ? 1 : 0,
  reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
  use: {
    baseURL: process.env.BASE_URL ?? 'http://localhost:18080',
    trace: 'retain-on-failure',
  },
  projects: [{ name: 'chromium', use: { ...devices['Desktop Chrome'] } }],
});
