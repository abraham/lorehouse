import { svelte } from '@sveltejs/vite-plugin-svelte';
import { defineConfig } from 'vite';

// `npm start` serves the SPA with HMR and forwards server routes to the Go
// server (`go run ./cmd/lorehouse serve`). changeOrigin stays false so cookies
// and the Origin check behave as they do behind the production proxy.
const backend = 'http://localhost:8080';
const serverRoutes = ['/api', '/auth', '/kiwix', '/mcp', '/opensearch.xml', '/healthz', '/readyz'];

export default defineConfig({
  plugins: [svelte()],
  server: {
    port: 5173,
    strictPort: true,
    proxy: Object.fromEntries(serverRoutes.map((route) => [route, { target: backend, changeOrigin: false }])),
  },
  build: {
    outDir: 'dist',
    assetsDir: 'assets',
    emptyOutDir: true,
  },
});
