import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render } from '@testing-library/react'
import { useState, type ReactNode } from 'react'
import { MemoryRouter } from 'react-router'
import { problem } from '../mocks/handlers'

/** A fresh cache per test, without retries, so errors show up at once. */
export function testQueryClient() {
  return new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: Infinity } } })
}

function Providers({ children, route = '/' }: { children: ReactNode; route?: string }) {
  const [client] = useState(testQueryClient)
  return (
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[route]}>{children}</MemoryRouter>
    </QueryClientProvider>
  )
}

/** A `wrapper` for renderHook: React Query and a router. */
export function providersAt(route = '/') {
  return ({ children }: { children: ReactNode }) => <Providers route={route}>{children}</Providers>
}

/** Renders `ui` with React Query and a router at `route`. */
export function renderWithProviders(ui: ReactNode, route = '/') {
  return render(<Providers route={route}>{ui}</Providers>)
}

/** A fetch stub that answers every request with the same problem+json. */
export function failingFetch(status: number, detail: string) {
  return async () => problem(status, status >= 500 ? 'Internal Server Error' : 'Bad Request', detail)
}
