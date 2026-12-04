import { fileURLToPath } from 'node:url'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { loadEnv } from 'vite'
import { defineConfig } from 'vitest/config'

// The web app is a static single-page app. The Go binary serves it, and the
// JSON API lives on the same origin under /api, so nothing is configured at
// build time: no API URL, no keys.
export default defineConfig(({ mode }) => {
  // Only the development server needs an address: the API it proxies to. It
  // comes from the environment, see scripts/env.sh.
  const env = loadEnv(mode, '.', '')

  return {
    plugins: [react(), tailwindcss()],
    server: {
      proxy: {
        '/api': { target: env.VITE_API_PROXY || 'http://127.0.0.1:8096', ws: true },
      },
    },
    build: {
      sourcemap: false,
      target: 'es2023',
      rollupOptions: {
        // The API reference is a page of its own, so the app never loads it.
        input: {
          main: fileURLToPath(new URL('./index.html', import.meta.url)),
          reference: fileURLToPath(new URL('./reference.html', import.meta.url)),
        },
      },
    },
    test: {
      environment: 'jsdom',
      globals: true,
      include: ['src/**/*.test.{ts,tsx}'],
      setupFiles: ['./src/test/setup.ts'],
    },
  }
})
