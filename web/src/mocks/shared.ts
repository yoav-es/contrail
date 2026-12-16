import type { AirlineSummary, AirportSummary, Problem } from '../api/client'
import { airlines, airports, routes, type FixtureAirline, type FixtureAirport } from './fixture'

// Helpers shared by the mock handlers (handlers.ts, connections.ts, stats.ts).

export const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })

export const problem = (status: number, title: string, detail: string) =>
  new Response(JSON.stringify({ type: 'about:blank', title, status, detail } satisfies Problem), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

export const badRequest = (detail: string) => problem(400, 'Bad Request', detail)
export const notFound = (detail: string) => problem(404, 'Not Found', detail)

export const round = (n: number, digits: number) => Math.round(n * 10 ** digits) / 10 ** digits

/**
 * Distance in km on the WGS84 ellipsoid (Vincenty's inverse formula),
 * unrounded. PostGIS `ST_Distance` on geography points measures on the same
 * ellipsoid, so this matches the API's numbers to well under 0.1 km.
 */
export function geodesicKm(a: FixtureAirport, b: FixtureAirport): number {
  const A = 6378137
  const f = 1 / 298.257223563
  const B = A * (1 - f)
  const rad = Math.PI / 180
  const L = (b.location.lon - a.location.lon) * rad
  const U1 = Math.atan((1 - f) * Math.tan(a.location.lat * rad))
  const U2 = Math.atan((1 - f) * Math.tan(b.location.lat * rad))
  const [sinU1, cosU1, sinU2, cosU2] = [Math.sin(U1), Math.cos(U1), Math.sin(U2), Math.cos(U2)]
  let lambda = L
  let sinSigma = 0
  let cosSigma = 1
  let sigma = 0
  let cos2Alpha = 1
  let cos2SigmaM = 0
  for (let i = 0; i < 200; i++) {
    const sinLambda = Math.sin(lambda)
    const cosLambda = Math.cos(lambda)
    sinSigma = Math.hypot(cosU2 * sinLambda, cosU1 * sinU2 - sinU1 * cosU2 * cosLambda)
    if (sinSigma === 0) return 0
    cosSigma = sinU1 * sinU2 + cosU1 * cosU2 * cosLambda
    sigma = Math.atan2(sinSigma, cosSigma)
    const sinAlpha = (cosU1 * cosU2 * sinLambda) / sinSigma
    cos2Alpha = 1 - sinAlpha * sinAlpha
    cos2SigmaM = cos2Alpha === 0 ? 0 : cosSigma - (2 * sinU1 * sinU2) / cos2Alpha
    const C = (f / 16) * cos2Alpha * (4 + f * (4 - 3 * cos2Alpha))
    const prev = lambda
    lambda =
      L +
      (1 - C) * f * sinAlpha * (sigma + C * sinSigma * (cos2SigmaM + C * cosSigma * (-1 + 2 * cos2SigmaM ** 2)))
    if (Math.abs(lambda - prev) < 1e-12) break
  }
  const u2 = (cos2Alpha * (A * A - B * B)) / (B * B)
  const k1 = 1 + (u2 / 16384) * (4096 + u2 * (-768 + u2 * (320 - 175 * u2)))
  const k2 = (u2 / 1024) * (256 + u2 * (-128 + u2 * (74 - 47 * u2)))
  const deltaSigma =
    k2 *
    sinSigma *
    (cos2SigmaM +
      (k2 / 4) *
        (cosSigma * (-1 + 2 * cos2SigmaM ** 2) -
          (k2 / 6) * cos2SigmaM * (-3 + 4 * sinSigma ** 2) * (-3 + 4 * cos2SigmaM ** 2)))
  return (B * k1 * (sigma - deltaSigma)) / 1000
}

/** The distance as the API returns it: rounded to 1 decimal. */
export const distanceKm = (a: FixtureAirport, b: FixtureAirport) => round(geodesicKm(a, b), 1)

export const byIata = new Map(airports.filter((a) => a.iata).map((a) => [a.iata!, a]))
export const airlineById = new Map(airlines.map((a) => [a.id, a]))

/** A route row with its airports and airline resolved. */
export const resolvedRoutes = routes.map((r) => ({
  ...r,
  from: byIata.get(r.src)!,
  to: byIata.get(r.dst)!,
  airline: airlineById.get(r.airlineId)!,
}))

export function summary(a: FixtureAirport): AirportSummary {
  const { ident, iata, name, type, municipality, country_code, location } = a
  return { ident, iata, name, type, municipality, country_code, location }
}

export function airlineSummary(a: FixtureAirline): AirlineSummary {
  const { id, name, iata, icao, country_code, active } = a
  return { id, name, iata, icao, country_code, active }
}

export function findAirport(code: string): FixtureAirport | undefined {
  const c = code.toUpperCase()
  return (
    (c.length === 3 ? byIata.get(c) : undefined) ??
    airports.find((a) => a.ident === c) ??
    airports.find((a) => a.icao === c)
  )
}

/** Same rule as the AirportCode parameter in openapi.yaml. */
export const validAirportCode = (code: string) => /^[A-Za-z0-9-]{3,10}$/.test(code)

/** Parses an integer query parameter, or returns a 400 problem. */
export function intParam(
  params: URLSearchParams,
  name: string,
  fallback: number,
  min: number,
  max: number,
): number | Response {
  const raw = params.get(name)
  if (raw === null) return fallback
  const n = Number(raw)
  if (!/^-?\d+$/.test(raw) || n < min || n > max) return badRequest(`${name} must be an integer from ${min} to ${max}`)
  return n
}

/** Parses an enum query parameter, or returns a 400 problem. */
export function enumParam<T extends string>(
  params: URLSearchParams,
  name: string,
  values: readonly T[],
  fallback: T,
): T | Response {
  const raw = params.get(name)
  if (raw === null) return fallback
  return (values as readonly string[]).includes(raw)
    ? (raw as T)
    : badRequest(`${name} must be one of ${values.join(', ')}`)
}
