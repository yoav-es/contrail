import createClient from 'openapi-fetch'
import type { components, paths } from './schema'

// Typed API client. Paths, query params and response bodies are all checked
// against api/openapi.yaml at compile time. Regenerate types with:
//   npm run gen:api
export const api = createClient<paths>({ baseUrl: '/api/v1' })

// Short aliases for the schemas the UI uses most.
export type Schemas = components['schemas']
export type AirportSummary = Schemas['AirportSummary']
export type Airport = Schemas['Airport']
export type AirlineSummary = Schemas['AirlineSummary']
export type Airline = Schemas['Airline']
export type Destination = Schemas['Destination']
export type Route = Schemas['Route']
export type Problem = Schemas['Problem']
