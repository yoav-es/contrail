import type { AirlineSummary, Airport, AirportSummary, Destination, Problem, Route } from '../api/client'
import { airlines, airports, countries, routes, type FixtureAirline, type FixtureAirport } from './fixture'

// A fake implementation of the API, in memory, over the fixture data.
// It follows api/openapi.yaml and docs/specs/api-static.md closely enough for
// the UI (ordering, filters, cursors, 400/404 problems) but it is not the
// spec's reference: fuzzy search is a plain substring match, and distances
// use the haversine formula, so they can differ from PostGIS by a few km.

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })

export const problem = (status: number, title: string, detail: string) =>
  new Response(JSON.stringify({ type: 'about:blank', title, status, detail } satisfies Problem), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

const badRequest = (detail: string) => problem(400, 'Bad Request', detail)
const notFound = (detail: string) => problem(404, 'Not Found', detail)

const round = (n: number, digits: number) => Math.round(n * 10 ** digits) / 10 ** digits

function distanceKm(a: FixtureAirport, b: FixtureAirport): number {
  const rad = Math.PI / 180
  const dLat = (b.location.lat - a.location.lat) * rad
  const dLon = (b.location.lon - a.location.lon) * rad
  const h =
    Math.sin(dLat / 2) ** 2 +
    Math.cos(a.location.lat * rad) * Math.cos(b.location.lat * rad) * Math.sin(dLon / 2) ** 2
  return round(2 * 6371.0088 * Math.asin(Math.sqrt(h)), 1)
}

const byIata = new Map(airports.filter((a) => a.iata).map((a) => [a.iata!, a]))

function summary(a: FixtureAirport): AirportSummary {
  const { ident, iata, name, type, municipality, country_code, location } = a
  return { ident, iata, name, type, municipality, country_code, location }
}

function airlineSummary(a: FixtureAirline): AirlineSummary {
  const { id, name, iata, icao, country_code, active } = a
  return { id, name, iata, icao, country_code, active }
}

function findAirport(code: string): FixtureAirport | undefined {
  const c = code.toUpperCase()
  return (
    (c.length === 3 ? byIata.get(c) : undefined) ??
    airports.find((a) => a.ident === c) ??
    airports.find((a) => a.icao === c)
  )
}

// Opaque cursors: base64 of the next offset. Clients must not parse them.
function paginate<T>(rows: T[], params: URLSearchParams): Response | { items: T[]; next_cursor: string | null } {
  const limitRaw = params.get('limit') ?? '50'
  const limit = Number(limitRaw)
  if (!/^\d+$/.test(limitRaw) || limit < 1 || limit > 200) return badRequest('limit must be between 1 and 200')
  let offset = 0
  const cursor = params.get('cursor')
  if (cursor !== null) {
    try {
      const parsed: unknown = JSON.parse(atob(cursor))
      if (typeof parsed !== 'object' || parsed === null || typeof (parsed as { o: unknown }).o !== 'number') {
        throw new Error('bad cursor')
      }
      offset = (parsed as { o: number }).o
    } catch {
      return badRequest('invalid cursor')
    }
  }
  const items = rows.slice(offset, offset + limit)
  const next = offset + limit < rows.length ? btoa(JSON.stringify({ o: offset + limit })) : null
  return { items, next_cursor: next }
}

const typeRank: Record<AirportSummary['type'], number> = {
  large_airport: 0,
  medium_airport: 1,
  small_airport: 2,
  seaplane_base: 3,
}

function listAirports(params: URLSearchParams): Response {
  const q = params.get('q')?.trim().toLowerCase()
  const country = params.get('country')
  if (country !== null && !/^[A-Z]{2}$/.test(country)) return badRequest('country must be two capital letters')
  const types = params.getAll('type')
  let rows = airports.filter((a) => (!country || a.country_code === country) && (types.length === 0 || types.includes(a.type)))
  if (q) {
    const exact = rows.filter((a) => [a.iata, a.icao, a.ident].some((c) => c?.toLowerCase() === q))
    const fuzzy = rows.filter(
      (a) => !exact.includes(a) && (a.name.toLowerCase().includes(q) || a.municipality?.toLowerCase().includes(q)),
    )
    rows = [...exact, ...fuzzy]
  } else {
    rows = [...rows].sort((a, b) => typeRank[a.type] - typeRank[b.type] || a.name.localeCompare(b.name) || a.id - b.id)
  }
  const page = paginate(rows.map(summary), params)
  return page instanceof Response ? page : json(page)
}

function airportDetail(a: FixtureAirport): Airport {
  const out = routes.filter((r) => r.src === a.iata)
  return {
    ...summary(a),
    icao: a.icao,
    country: a.country,
    region_code: a.region_code,
    elevation_ft: a.elevation_ft,
    scheduled_service: a.scheduled_service,
    stats: {
      routes_out: out.length,
      routes_in: routes.filter((r) => r.dst === a.iata).length,
      destinations: new Set(out.map((r) => r.dst)).size,
      airlines: new Set(out.map((r) => r.airlineId)).size,
    },
  }
}

function airportRoutes(a: FixtureAirport, direction: string): Response {
  if (direction !== 'out' && direction !== 'in') return badRequest('direction must be "out" or "in"')
  const groups = new Map<string, Destination>()
  for (const r of routes) {
    const here = direction === 'out' ? r.src : r.dst
    if (here !== a.iata) continue
    const other = byIata.get(direction === 'out' ? r.dst : r.src)!
    const airline = airlines.find((l) => l.id === r.airlineId)!
    let group = groups.get(other.ident)
    if (!group) {
      group = { airport: summary(other), distance_km: distanceKm(a, other), airlines: [] }
      groups.set(other.ident, group)
    }
    group.airlines.push({
      id: airline.id,
      name: airline.name,
      iata: airline.iata,
      codeshare: r.codeshare,
      stops: r.stops,
      equipment: r.equipment,
    })
  }
  const items = [...groups.values()]
  for (const d of items) d.airlines.sort((x, y) => x.name.localeCompare(y.name))
  items.sort(
    (x, y) =>
      y.airlines.length - x.airlines.length ||
      x.distance_km - y.distance_km ||
      x.airport.ident.localeCompare(y.airport.ident),
  )
  return json({ airport: summary(a), items })
}

const routeCount = (id: number) => routes.filter((r) => r.airlineId === id).length

function listAirlines(params: URLSearchParams): Response {
  const q = params.get('q')?.trim().toLowerCase()
  const country = params.get('country')
  if (country !== null && !/^[A-Z]{2}$/.test(country)) return badRequest('country must be two capital letters')
  const active = params.get('active')
  if (active !== null && active !== 'true' && active !== 'false') return badRequest('active must be true or false')
  let rows = airlines.filter(
    (a) => (!country || a.country_code === country) && (active === null || String(a.active) === active),
  )
  if (q) {
    const exact = rows.filter((a) => [a.iata, a.icao].some((c) => c?.toLowerCase() === q))
    const fuzzy = rows.filter((a) => !exact.includes(a) && a.name.toLowerCase().includes(q))
    rows = [...exact, ...fuzzy]
  } else {
    rows = [...rows].sort((a, b) => routeCount(b.id) - routeCount(a.id) || a.name.localeCompare(b.name) || a.id - b.id)
  }
  const page = paginate(rows.map(airlineSummary), params)
  return page instanceof Response ? page : json(page)
}

function airlineRoutes(a: FixtureAirline): Route[] {
  return routes
    .filter((r) => r.airlineId === a.id)
    .sort((x, y) => x.src.localeCompare(y.src) || x.dst.localeCompare(y.dst) || x.id - y.id)
    .map((r) => {
      const src = byIata.get(r.src)!
      const dst = byIata.get(r.dst)!
      return {
        src: summary(src),
        dst: summary(dst),
        distance_km: distanceKm(src, dst),
        codeshare: r.codeshare,
        stops: r.stops,
        equipment: r.equipment,
      }
    })
}

function findAirline(raw: string): Response | FixtureAirline {
  if (!/^\d+$/.test(raw) || Number(raw) < 1) return badRequest('airline id must be a positive integer')
  return airlines.find((a) => a.id === Number(raw)) ?? notFound(`airline ${raw} not found`)
}

/** Answers one API request from the fixture. Exported for tests. */
export function handle(method: string, url: URL): Response {
  if (method !== 'GET') return problem(405, 'Method Not Allowed', `${method} is not supported`)
  const path = url.pathname.replace(/^\/api\/v1/, '')
  const params = url.searchParams
  let m: RegExpMatchArray | null

  if (path === '/healthz') return json({ status: 'ok' })
  if (path === '/readyz') return json({ status: 'ready' })
  if (path === '/countries') return json({ items: [...countries].sort((a, b) => a.name.localeCompare(b.name)) })
  if (path === '/airports') return listAirports(params)
  if ((m = path.match(/^\/airports\/([^/]+)(\/routes)?$/))) {
    const code = decodeURIComponent(m[1])
    const airport = findAirport(code)
    if (!airport) return notFound(`airport "${code}" not found`)
    return m[2] ? airportRoutes(airport, params.get('direction') ?? 'out') : json(airportDetail(airport))
  }
  if (path === '/airlines') return listAirlines(params)
  if ((m = path.match(/^\/airlines\/([^/]+)(\/routes)?$/))) {
    const airline = findAirline(decodeURIComponent(m[1]))
    if (airline instanceof Response) return airline
    if (m[2]) return json({ airline: airlineSummary(airline), items: airlineRoutes(airline) })
    const rs = airlineRoutes(airline)
    const served = new Map<string, AirportSummary>()
    for (const r of rs) {
      served.set(r.src.ident, r.src)
      served.set(r.dst.ident, r.dst)
    }
    return json({
      ...airline,
      stats: {
        routes: rs.length,
        airports: served.size,
        countries: new Set([...served.values()].map((s) => s.country_code)).size,
      },
    })
  }
  return notFound(`no mock for ${path}`)
}

/**
 * A drop-in replacement for `fetch` that answers /api/v1 requests from the
 * fixture. Use it in tests with `vi.stubGlobal('fetch', createMockFetch())`.
 */
export function createMockFetch(options: { delayMs?: number } = {}) {
  return async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const request = input instanceof Request ? input : new Request(input, init)
    if (options.delayMs) await new Promise((resolve) => setTimeout(resolve, options.delayMs))
    return handle(request.method, new URL(request.url))
  }
}
