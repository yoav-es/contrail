import { QueryClientProvider } from '@tanstack/react-query'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { BrowserRouter } from 'react-router'
import { createQueryClient } from './api/queryClient'
import App from './App.tsx'
import './index.css'

async function start() {
  // `npm run dev:mock`: serve the API from the fixture, no backend needed.
  // The condition is a build-time constant, so production builds drop it.
  if (import.meta.env.MODE === 'mock') {
    const { installMockApi } = await import('./mocks/install')
    installMockApi()
  }

  const queryClient = createQueryClient()
  createRoot(document.getElementById('root')!).render(
    <StrictMode>
      <QueryClientProvider client={queryClient}>
        <BrowserRouter>
          <App />
        </BrowserRouter>
      </QueryClientProvider>
    </StrictMode>,
  )
}

void start()
