import { svelte } from '@sveltejs/vite-plugin-svelte';
import { playwright } from '@vitest/browser-playwright';
import { defineConfig } from 'vitest/config';

// `npm start` serves the SPA with HMR and forwards server routes to the Go
// server (`go run ./cmd/lorehouse serve`). changeOrigin stays false so cookies
// and the Origin check behave as they do behind the production proxy.
const backend = 'http://localhost:8080';
const serverRoutes = ['/api', '/auth', '/kiwix', '/mcp', '/opensearch.xml', '/healthz', '/readyz'];

export default defineConfig({
  plugins: [svelte()],
  server: {
    port: 5173,
    strictPort: !process.env.VITEST, // test runs pick free ports, so several can run at once
    proxy: Object.fromEntries(serverRoutes.map((route) => [route, { target: backend, changeOrigin: false }])),
  },
  build: {
    outDir: 'dist',
    assetsDir: 'assets',
    emptyOutDir: true,
  },
  // Unit tests run in headless Chromium; each test file gets fresh modules.
  test: {
    include: ['src/**/*.test.ts'],
    setupFiles: ['src/test/setup.ts'],
    browser: {
      enabled: true,
      provider: playwright(),
      headless: true,
      instances: [{ browser: 'chromium' }],
    },
    coverage: {
      provider: 'v8',
      include: ['src/**/*.{ts,svelte}'],
      // Types only, the bootstrap, and the wrapper around full page loads
      // (which would navigate the test frame away).
      exclude: ['src/**/*.test.ts', 'src/test/**', 'src/lib/types.ts', 'src/main.ts', 'src/lib/location.ts'],
      reporter: ['text', 'html'],
      // Every file: all of its lines and functions run in a test. Statements
      // and branches sit just under the lowest file: the misses are fallbacks
      // the Svelte compiler adds to template expressions ({x} when x is null),
      // which the pages never reach.
      thresholds: { perFile: true, lines: 100, functions: 100, statements: 97, branches: 50 },
    },
  },
});
