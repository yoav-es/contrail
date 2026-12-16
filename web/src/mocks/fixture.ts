import type { Airline, Airport, Country } from '../api/client'

// A TypeScript copy of backend/internal/testdb/fixtures/static_small.sql,
// so the web mocks return the same rows the API tests use. Keep in sync.

export const countries: Country[] = [
  { code: 'AE', name: 'United Arab Emirates', continent: 'AS' },
  { code: 'DE', name: 'Germany', continent: 'EU' },
  { code: 'FR', name: 'France', continent: 'EU' },
  { code: 'GB', name: 'United Kingdom', continent: 'EU' },
  { code: 'IL', name: 'Israel', continent: 'AS' },
  { code: 'TR', name: 'Turkey', continent: 'AS' },
  { code: 'US', name: 'United States', continent: 'NA' },
]

const countryByCode = new Map(countries.map((c) => [c.code, c]))

type AirportRow = [
  id: number,
  ident: string,
  iata: string | null,
  name: string,
  type: Airport['type'],
  municipality: string,
  country: string,
  region: string,
  elevationFt: number,
  scheduled: boolean,
  lat: number,
  lon: number,
]

const airportRows: AirportRow[] = [
  [1, 'LLBG', 'TLV', 'Ben Gurion International Airport', 'large_airport', 'Tel Aviv', 'IL', 'IL-M', 135, true, 32.0114, 34.8867],
  [2, 'LLER', 'ETM', 'Ramon International Airport', 'medium_airport', 'Eilat', 'IL', 'IL-D', 288, true, 29.7237, 35.0114],
  [3, 'LLHZ', null, 'Herzliya Airport', 'small_airport', 'Herzliya', 'IL', 'IL-TA', 120, false, 32.1806, 34.8347],
  [4, 'EGLL', 'LHR', 'London Heathrow Airport', 'large_airport', 'London', 'GB', 'GB-ENG', 83, true, 51.4706, -0.461941],
  [5, 'EGKK', 'LGW', 'London Gatwick Airport', 'large_airport', 'London', 'GB', 'GB-ENG', 202, true, 51.1481, -0.190278],
  [6, 'LFPG', 'CDG', 'Charles de Gaulle International Airport', 'large_airport', 'Paris', 'FR', 'FR-IDF', 392, true, 49.0128, 2.55],
  [7, 'EDDF', 'FRA', 'Frankfurt am Main Airport', 'large_airport', 'Frankfurt', 'DE', 'DE-HE', 364, true, 50.0333, 8.57056],
  [8, 'KJFK', 'JFK', 'John F Kennedy International Airport', 'large_airport', 'New York', 'US', 'US-NY', 13, true, 40.6398, -73.7789],
  [9, 'OMDB', 'DXB', 'Dubai International Airport', 'large_airport', 'Dubai', 'AE', 'AE-DU', 62, true, 25.2528, 55.3644],
  [10, 'LTFM', 'IST', 'Istanbul Airport', 'large_airport', 'Istanbul', 'TR', 'TR-34', 325, true, 41.2753, 28.7519],
]

/** Airports with everything except `stats`, which the handlers compute. */
export type FixtureAirport = Omit<Airport, 'stats'> & { id: number }

export const airports: FixtureAirport[] = airportRows.map(
  ([id, ident, iata, name, type, municipality, country, region, elevationFt, scheduled, lat, lon]) => ({
    id,
    ident,
    iata,
    icao: ident,
    name,
    type,
    municipality,
    country_code: country,
    country: countryByCode.get(country)!,
    region_code: region,
    elevation_ft: elevationFt,
    scheduled_service: scheduled,
    location: { lat, lon },
  }),
)

/** Airlines with everything except `stats`. */
export type FixtureAirline = Omit<Airline, 'stats'>

const airlineRows: [number, string, string | null, string | null, string | null, string | null, boolean][] = [
  [1, 'El Al Israel Airlines', 'LY', 'ELY', 'ELAL', 'IL', true],
  [2, 'British Airways', 'BA', 'BAW', 'SPEEDBIRD', 'GB', true],
  [3, 'Lufthansa', 'LH', 'DLH', 'LUFTHANSA', 'DE', true],
  [4, 'Emirates', 'EK', 'UAE', 'EMIRATES', 'AE', true],
  [5, "Sun d'Or International Airlines", '7L', 'ERO', 'ORTAL', 'IL', false],
  [6, 'Unknown Charter', null, null, null, null, true],
]

export const airlines: FixtureAirline[] = airlineRows.map(
  ([id, name, iata, icao, callsign, country, active]) => ({
    id,
    name,
    alias: null,
    iata,
    icao,
    callsign,
    country_code: country,
    country: country ? countryByCode.get(country)! : null,
    active,
  }),
)

export interface FixtureRoute {
  id: number
  airlineId: number
  src: string // IATA
  dst: string
  codeshare: boolean
  stops: number
  equipment: string[]
}

const routeRows: [number, string, string, boolean, number, string[]][] = [
  // El Al
  [1, 'TLV', 'LHR', false, 0, ['789']],
  [1, 'LHR', 'TLV', false, 0, ['789']],
  [1, 'TLV', 'JFK', false, 0, ['789', '77W']],
  [1, 'JFK', 'TLV', false, 0, ['789', '77W']],
  [1, 'TLV', 'CDG', false, 0, ['738']],
  [1, 'CDG', 'TLV', false, 0, ['738']],
  [1, 'TLV', 'ETM', false, 0, ['738']],
  [1, 'ETM', 'TLV', false, 0, ['738']],
  [1, 'TLV', 'FRA', true, 0, ['320']],
  [1, 'TLV', 'IST', false, 0, ['738']],
  // British Airways
  [2, 'LHR', 'TLV', false, 0, ['320']],
  [2, 'TLV', 'LHR', false, 0, ['320']],
  [2, 'LHR', 'JFK', false, 0, ['77W', '388']],
  [2, 'JFK', 'LHR', false, 0, ['77W', '388']],
  [2, 'LHR', 'DXB', false, 0, ['388']],
  [2, 'LHR', 'CDG', false, 0, ['320']],
  [2, 'LGW', 'TLV', false, 0, ['320']],
  // Lufthansa
  [3, 'FRA', 'TLV', false, 0, ['320']],
  [3, 'TLV', 'FRA', false, 0, ['320']],
  [3, 'FRA', 'JFK', false, 0, ['388']],
  [3, 'FRA', 'LHR', false, 0, ['320']],
  [3, 'FRA', 'IST', false, 0, ['320']],
  [3, 'IST', 'JFK', false, 1, ['789']],
  // Emirates
  [4, 'DXB', 'TLV', false, 0, ['77W']],
  [4, 'TLV', 'DXB', false, 0, ['77W']],
  [4, 'DXB', 'LHR', false, 0, ['388']],
  [4, 'DXB', 'JFK', false, 0, ['388']],
  // Unknown Charter
  [6, 'TLV', 'ETM', false, 0, []],
]

export const routes: FixtureRoute[] = routeRows.map(([airlineId, src, dst, codeshare, stops, equipment], i) => ({
  id: i + 1,
  airlineId,
  src,
  dst,
  codeshare,
  stops,
  equipment,
}))
