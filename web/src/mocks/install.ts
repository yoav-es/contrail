import { MockEventSource } from './eventSource'
import { createMockFetch } from './handlers'

// Used by `npm run dev:mock`: answers /api/* from the fixture so the UI can
// be developed without the Go API. Other requests go to the network.
export function installMockApi() {
  const realFetch = globalThis.fetch.bind(globalThis)
  const mockFetch = createMockFetch({ delayMs: 250 })
  globalThis.fetch = (input, init) => {
    const url = new URL(input instanceof Request ? input.url : String(input), window.location.href)
    return url.pathname.startsWith('/api/') ? mockFetch(input, init) : realFetch(input, init)
  }
  // The live stream: EventSource bypasses fetch, so swap it too.
  globalThis.EventSource = MockEventSource as unknown as typeof EventSource
}
