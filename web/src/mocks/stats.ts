import type { CountryStats, DistanceHistogram, NetworkAirport, TopAirport } from '../api/client'
import { airlines, airports, countries } from './fixture'
import { enumParam, geodesicKm, intParam, json, notFound, resolvedRoutes, round, summary } from './shared'

// GET /stats/*, following docs/specs/stats-cache.md: rows whose ranking
// measure is 0 are left out, ties are broken by ident / country code.

const rowKm = resolvedRoutes.map((r) => geodesicKm(r.from, r.to)) // unrounded, like routes.distance_km

function topAirports(params: URLSearchParams): Response {
  const by = enumParam(params, 'by', ['routes', 'destinations', 'airlines'] as const, 'routes')
  if (by instanceof Response) return by
  const limit = intParam(params, 'limit', 20, 1, 100)
  if (limit instanceof Response) return limit
  const rows: (TopAirport & { ident: string })[] = airports.map((a) => {
    const out = resolvedRoutes.filter((r) => r.from.ident === a.ident)
    return {
      ident: a.ident,
      airport: summary(a),
      routes: out.length,
      destinations: new Set(out.map((r) => r.to.ident)).size,
      airlines: new Set(out.map((r) => r.airlineId)).size,
    }
  })
  const items = rows
    .filter((r) => r[by] > 0)
    .sort((x, y) => y[by] - x[by] || x.ident.localeCompare(y.ident))
    .slice(0, limit)
    .map(({ airport, routes, destinations, airlines }) => ({ airport, routes, destinations, airlines }))
  return json({ by, items })
}

/** Continuous percentile over sorted values, like PostgreSQL's percentile_cont. */
function percentileCont(sorted: number[], p: number): number {
  const pos = p * (sorted.length - 1)
  const lo = Math.floor(pos)
  const hi = Math.ceil(pos)
  return sorted[lo] + (sorted[hi] - sorted[lo]) * (pos - lo)
}

function histogram(params: URLSearchParams): Response {
  const raw = enumParam(params, 'bucket_km', ['250', '500', '1000', '2000'] as const, '500')
  if (raw instanceof Response) return raw
  const bucket = Number(raw)
  const sorted = [...rowKm].sort((a, b) => a - b)
  if (sorted.length === 0) {
    return json({ bucket_km: bucket, summary: { routes: 0, median_km: null, p90_km: null, max_km: null }, items: [] })
  }
  const max = sorted[sorted.length - 1]
  const counts = new Array<number>(Math.floor(max / bucket) + 1).fill(0)
  for (const km of sorted) counts[Math.floor(km / bucket)]++
  const body: DistanceHistogram = {
    bucket_km: bucket,
    summary: {
      routes: sorted.length,
      median_km: round(percentileCont(sorted, 0.5), 1),
      p90_km: round(percentileCont(sorted, 0.9), 1),
      max_km: round(max, 1),
    },
    items: counts.map((routes, i) => ({ from_km: i * bucket, to_km: (i + 1) * bucket, routes })),
  }
  return json(body)
}

function countryStats(params: URLSearchParams): Response {
  const by = enumParam(params, 'by', ['routes', 'airports', 'airlines'] as const, 'routes')
  if (by instanceof Response) return by
  const limit = intParam(params, 'limit', 20, 1, 250)
  if (limit instanceof Response) return limit
  const rows: CountryStats[] = countries.map((c) => ({
    country: c,
    airports: airports.filter((a) => a.country_code === c.code).length,
    routes: resolvedRoutes.filter((r) => r.from.country_code === c.code).length,
    airlines: airlines.filter((a) => a.country_code === c.code).length,
  }))
  const items = rows
    .filter((r) => r[by] > 0)
    .sort((x, y) => y[by] - x[by] || x.country.code.localeCompare(y.country.code))
    .slice(0, limit)
  return json({ by, items })
}

function network(params: URLSearchParams): Response {
  const limit = intParam(params, 'limit', 500, 1, 2000)
  if (limit instanceof Response) return limit
  const items: NetworkAirport[] = airports
    .map((a) => {
      const out = resolvedRoutes.filter((r) => r.from.ident === a.ident)
      const inbound = resolvedRoutes.filter((r) => r.to.ident === a.ident)
      return {
        airport: summary(a),
        routes: out.length + inbound.length,
        destinations: new Set(out.map((r) => r.to.ident)).size,
      }
    })
    .filter((r) => r.routes > 0)
    .sort((x, y) => y.routes - x.routes || x.airport.ident.localeCompare(y.airport.ident))
    .slice(0, limit)
  return json({ items })
}

export function handleStats(path: string, params: URLSearchParams): Response {
  switch (path) {
    case '/stats/airports/top':
      return topAirports(params)
    case '/stats/routes/distance-histogram':
      return histogram(params)
    case '/stats/countries':
      return countryStats(params)
    case '/stats/network':
      return network(params)
    default:
      return notFound(`no mock for ${path}`)
  }
}
