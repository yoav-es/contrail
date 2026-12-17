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
export type Itinerary = Schemas['Itinerary']
export type Leg = Schemas['Leg']
export type LegAirline = Leg['airlines'][number]
export type TopAirport = Schemas['TopAirport']
export type DistanceBucket = Schemas['DistanceBucket']
export type CountryStats = Schemas['CountryStats']
export type NetworkAirport = Schemas['NetworkAirport']

// Response bodies and query options of the M4 endpoints.
// (A conditional type: /live/stream answers text/event-stream, not JSON,
// so "the JSON body" only exists for some paths.)
type Ok<P extends keyof paths> = paths[P]['get']['responses'][200]['content'] extends { 'application/json': infer J }
  ? J
  : never
type Query<P extends keyof paths> = NonNullable<paths[P]['get']['parameters']['query']>
export type Connections = Ok<'/connections'>
export type ConnectionsQuery = Query<'/connections'>
export type DistanceHistogram = Ok<'/stats/routes/distance-histogram'>
export type TopAirportsBy = NonNullable<Query<'/stats/airports/top'>['by']>
export type CountriesBy = NonNullable<Query<'/stats/countries'>['by']>
export type BucketKm = NonNullable<Query<'/stats/routes/distance-histogram'>['bucket_km']>

// The live layer (M7).
export type LiveStatus = Schemas['LiveStatus']
export type LiveAircraft = Schemas['LiveAircraft']
export type LiveSnapshot = Schemas['LiveSnapshot']
export type LiveTrack = Schemas['LiveTrack']
export type LiveTrackPoint = LiveTrack['points'][number]
export type LiveHistory = Schemas['LiveHistory']
export type LiveHistoryItem = LiveHistory['items'][number]
