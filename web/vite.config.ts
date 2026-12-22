import { defineConfig } from 'vitest/config';
import react from '@vitejs/plugin-react';
import tailwind from '@tailwindcss/vite';

// The API is the Go server (backend, PORT 8080). In development the page and
// the API share this origin through the proxy, so the session cookie and the
// CSRF check (Sec-Fetch-Site: same-origin) behave as in production, where both
// are served from one host.
export default defineConfig({
  plugins: [react(), tailwind()],
  // The page's policy (backend security.baseCSP) loads fonts from this origin
  // only, so a font (KaTeX's) is a file of its own, never a data: URL.
  build: {
    assetsInlineLimit: (file) => (/\.(woff2?|ttf|otf|eot)$/.test(file) ? false : undefined),
  },
  server: {
    proxy: {
      '/api': { target: process.env.NEXUS_API ?? 'http://localhost:8080' },
    },
  },
  test: {
    environment: 'jsdom',
    globals: true,
    setupFiles: ['./src/test/setup.ts'],
  },
});
