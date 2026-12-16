import type { AirportSummary } from '../api/client'

const km = new Intl.NumberFormat('en', { maximumFractionDigits: 0 })
const count = new Intl.NumberFormat('en')

export const formatKm = (value: number) => `${km.format(value)} km`
export const formatCount = (value: number) => count.format(value)

/** The code people know an airport by: IATA if it has one, else its ident. */
export const airportCode = (a: Pick<AirportSummary, 'iata' | 'ident'>) => a.iata ?? a.ident

/** "London, GB" or just "GB" when the city is unknown. */
export const airportPlace = (a: Pick<AirportSummary, 'municipality' | 'country_code'>) =>
  a.municipality ? `${a.municipality}, ${a.country_code}` : a.country_code

export const airportTypeLabel: Record<AirportSummary['type'], string> = {
  large_airport: 'Large airport',
  medium_airport: 'Medium airport',
  small_airport: 'Small airport',
  seaplane_base: 'Seaplane base',
}

/** Escapes text for the globe's HTML tooltips (they are set as innerHTML). */
export function escapeHtml(text: string): string {
  return text.replace(/[&<>"']/g, (c) => `&#${c.charCodeAt(0)};`)
}
