import createClient from 'openapi-fetch'
import type { components, paths } from './schema'

// Typed API client. Paths, query params and response bodies are all checked
// against api/openapi.yaml at compile time. Regenerate types with:
//   npm run gen:api
//
// Two small choices make the client easy to mock:
// - The base URL is absolute (built from the page origin). Node's Request,
//   which tests run on, rejects relative URLs; browsers don't care.
// - `fetch` is looked up on every call, not captured once at import time,
//   so tests (and `npm run dev:mock`) can swap `globalThis.fetch`.
const origin = typeof window === 'undefined' ? 'http://localhost' : window.location.origin

export const api = createClient<paths>({
  baseUrl: `${origin}/api/v1`,
  fetch: (request) => globalThis.fetch(request),
})

// Short aliases for the schemas the UI uses most.
export type Schemas = components['schemas']
export type AirportSummary = Schemas['AirportSummary']
export type Airport = Schemas['Airport']
export type AirlineSummary = Schemas['AirlineSummary']
export type Airline = Schemas['Airline']
export type Country = Schemas['Country']
export type Destination = Schemas['Destination']
export type DestinationAirline = Destination['airlines'][number]
export type Route = Schemas['Route']
export type Problem = Schemas['Problem']
export type Direction = 'out' | 'in'
