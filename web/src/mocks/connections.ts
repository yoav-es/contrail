import type { Connections, Itinerary, LegAirline } from '../api/client'
import type { FixtureAirport } from './fixture'
import {
  badRequest,
  findAirport,
  geodesicKm,
  intParam,
  json,
  notFound,
  resolvedRoutes,
  round,
  summary,
  validAirportCode,
} from './shared'

// GET /connections, following docs/specs/connections.md: a depth-first
// search over the directed leg graph, simple paths only, capped by the
// detour factor, one itinerary per airport sequence.

interface Edge {
  to: FixtureAirport
  km: number // unrounded
  airlines: LegAirline[]
}

// Adjacency map: airport ident -> outgoing legs (one per distinct pair).
const graph = new Map<string, Map<string, Edge>>()
for (const r of resolvedRoutes) {
  const out = graph.get(r.from.ident) ?? new Map<string, Edge>()
  graph.set(r.from.ident, out)
  const edge = out.get(r.to.ident) ?? { to: r.to, km: geodesicKm(r.from, r.to), airlines: [] }
  out.set(r.to.ident, edge)
  edge.airlines.push({ id: r.airline.id, name: r.airline.name, iata: r.airline.iata, codeshare: r.codeshare, stops: r.stops })
}
for (const out of graph.values()) for (const e of out.values()) e.airlines.sort((x, y) => x.name.localeCompare(y.name))

export function handleConnections(params: URLSearchParams): Response {
  const fromCode = params.get('from')
  const toCode = params.get('to')
  if (fromCode === null || toCode === null) return badRequest('from and to are required')
  if (!validAirportCode(fromCode) || !validAirportCode(toCode)) return badRequest('from and to must be airport codes')
  const maxStops = intParam(params, 'max_stops', 1, 0, 2)
  if (maxStops instanceof Response) return maxStops
  const limit = intParam(params, 'limit', 20, 1, 50)
  if (limit instanceof Response) return limit
  const detourRaw = params.get('max_detour')
  const maxDetour = detourRaw === null ? 1.5 : Number(detourRaw)
  if (detourRaw !== null && (detourRaw.trim() === '' || !(maxDetour >= 1 && maxDetour <= 3))) {
    return badRequest('max_detour must be a number from 1 to 3')
  }
  const sameRaw = params.get('same_airline')
  if (sameRaw !== null && sameRaw !== 'true' && sameRaw !== 'false') return badRequest('same_airline must be true or false')
  const sameAirline = sameRaw === 'true'

  const from = findAirport(fromCode)
  if (!from) return notFound(`airport "${fromCode}" not found`)
  const to = findAirport(toCode)
  if (!to) return notFound(`airport "${toCode}" not found`)
  if (from.ident === to.ident) return badRequest('from and to must be different airports')

  const direct = geodesicKm(from, to)
  const cap = maxDetour * direct
  const found: { path: FixtureAirport[]; edges: Edge[]; km: number }[] = []

  const walk = (path: FixtureAirport[], edges: Edge[], km: number) => {
    const here = path[path.length - 1]
    if (here.ident === to.ident) {
      found.push({ path, edges, km })
      return
    }
    if (edges.length === maxStops + 1) return
    for (const e of graph.get(here.ident)?.values() ?? []) {
      if (path.some((p) => p.ident === e.to.ident)) continue // simple paths only
      const total = km + e.km
      // The straight line to the goal is a lower bound on what's left (A*-style pruning).
      if (total + geodesicKm(e.to, to) > cap * (1 + 1e-12)) continue
      walk([...path, e.to], [...edges, e], total)
    }
  }
  walk([from], [], 0)

  const items: (Itinerary & { key: string[]; km: number })[] = []
  for (const f of found) {
    if (f.km > cap) continue
    let legsAirlines = f.edges.map((e) => e.airlines)
    if (sameAirline) {
      const common = f.edges
        .map((e) => new Set(e.airlines.map((a) => a.id)))
        .reduce((acc, s) => new Set([...acc].filter((id) => s.has(id))))
      if (common.size === 0) continue
      legsAirlines = legsAirlines.map((ls) => ls.filter((a) => common.has(a.id)))
    }
    items.push({
      key: f.path.map((p) => p.ident),
      km: f.km,
      stops: f.edges.length - 1,
      total_distance_km: round(f.km, 1),
      detour_factor: round(f.km / direct, 3),
      legs: f.edges.map((e, i) => ({
        src: summary(f.path[i]),
        dst: summary(e.to),
        distance_km: round(e.km, 1),
        airlines: legsAirlines[i],
      })),
    })
  }

  items.sort((x, y) => x.km - y.km || x.stops - y.stops || compareSeq(x.key, y.key))
  const body: Connections = {
    from: summary(from),
    to: summary(to),
    direct_distance_km: round(direct, 1),
    items: items.slice(0, limit).map(({ stops, total_distance_km, detour_factor, legs }) => ({
      stops,
      total_distance_km,
      detour_factor,
      legs,
    })),
  }
  return json(body)
}

function compareSeq(a: string[], b: string[]): number {
  for (let i = 0; i < Math.min(a.length, b.length); i++) {
    const c = a[i] < b[i] ? -1 : a[i] > b[i] ? 1 : 0
    if (c !== 0) return c
  }
  return a.length - b.length
}
