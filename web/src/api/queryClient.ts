import { QueryClient } from '@tanstack/react-query'
import { shouldRetry } from './errors'

// The cache that every useQuery reads from. The route data is static
// (a ~2014 snapshot), so responses stay fresh for 10 minutes.
export function createQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: 10 * 60 * 1000,
        retry: shouldRetry,
        refetchOnWindowFocus: false,
      },
    },
  })
}
