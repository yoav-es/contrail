/// <reference types="vitest/config" />
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

// https://vite.dev/config/
export default defineConfig({
  plugins: [react()],
  server: {
    // `npm run dev` on the host: forward API calls to the Go service.
    proxy: {
      '/api': 'http://localhost:8080',
    },
  },
  test: {
    // jsdom: a browser DOM in Node, without a GPU. WebGL doesn't exist
    // there, so tests mock react-globe.gl (see src/test/setup.tsx).
    environment: 'jsdom',
    setupFiles: ['./src/test/setup.tsx'],
    css: { modules: { classNameStrategy: 'non-scoped' } },
  },
})
