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
})
