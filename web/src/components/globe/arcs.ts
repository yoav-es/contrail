import type { AirportSummary, Destination, Direction, Route } from '../../api/client'
import { airportCode, escapeHtml, formatKm } from '../../lib/format'

// Pure functions that turn API responses into what the globe draws.
// No React and no three.js here, so they are easy to unit-test.

export interface GlobeArc {
  id: string
  startLat: number
  startLng: number
  endLat: number
  endLng: number
  /** Relative thickness, 1 = thinnest. */
  weight: number
  /** HTML shown when the arc is hovered. */
  label: string
}

export interface GlobePoint {
  /** The airport ident, unique. */
  id: string
  code: string
  lat: number
  lng: number
  role: 'origin' | 'other'
  label: string
}

export interface GlobeData {
  arcs: GlobeArc[]
  points: GlobePoint[]
}

const point = (a: AirportSummary, role: GlobePoint['role']): GlobePoint => ({
  id: a.ident,
  code: airportCode(a),
  lat: a.location.lat,
  lng: a.location.lon,
  role,
  label: `<b>${escapeHtml(airportCode(a))}</b> ${escapeHtml(a.name)}`,
})

/**
 * Arcs from one airport to each of its destinations (or from each origin,
 * for direction "in"). The API already returns one item per airport pair,
 * so there is nothing to dedupe; the weight is the number of airlines.
 */
export function destinationArcs(origin: AirportSummary, items: Destination[], direction: Direction = 'out'): GlobeData {
  const arcs = items.map((d): GlobeArc => {
    const [from, to] = direction === 'out' ? [origin, d.airport] : [d.airport, origin]
    const names = d.airlines.map((l) => escapeHtml(l.name))
    return {
      id: `${from.ident}-${to.ident}`,
      startLat: from.location.lat,
      startLng: from.location.lon,
      endLat: to.location.lat,
      endLng: to.location.lon,
      weight: d.airlines.length,
      label:
        `<b>${escapeHtml(airportCode(from))} → ${escapeHtml(airportCode(to))}</b> ${escapeHtml(d.airport.name)}<br>` +
        `${formatKm(d.distance_km)} · ${names.join(', ')}`,
    }
  })
  return { arcs, points: [point(origin, 'origin'), ...items.map((d) => point(d.airport, 'other'))] }
}

/**
 * An airline's network. The API returns one row per route, so A→B and B→A
 * are two rows (and an airline can list a pair twice, e.g. once as a
 * codeshare). The globe draws one arc per unordered airport pair: a big
 * carrier's thousands of routes become far fewer arcs, which keeps
 * rendering fast. Points are deduped by airport too.
 */
export function networkArcs(routes: Route[]): GlobeData {
  const pairs = new Map<string, { a: AirportSummary; b: AirportSummary; distance: number; ab: boolean; ba: boolean; rows: number }>()
  const airports = new Map<string, AirportSummary>()

  for (const r of routes) {
    airports.set(r.src.ident, r.src)
    airports.set(r.dst.ident, r.dst)
    // Order the pair so that A→B and B→A share a key.
    const forward = r.src.ident < r.dst.ident
    const [a, b] = forward ? [r.src, r.dst] : [r.dst, r.src]
    const key = `${a.ident}-${b.ident}`
    const pair = pairs.get(key) ?? { a, b, distance: r.distance_km, ab: false, ba: false, rows: 0 }
    if (forward) pair.ab = true
    else pair.ba = true
    pair.rows++
    pairs.set(key, pair)
  }

  const arcs = [...pairs.entries()].map(([key, p]): GlobeArc => {
    const arrow = p.ab && p.ba ? '⇄' : '→'
    // For one-way pairs, draw the arc in the direction actually flown.
    const [from, to] = p.ab || !p.ba ? [p.a, p.b] : [p.b, p.a]
    return {
      id: key,
      startLat: from.location.lat,
      startLng: from.location.lon,
      endLat: to.location.lat,
      endLng: to.location.lon,
      weight: p.ab && p.ba ? 2 : 1,
      label: `<b>${escapeHtml(airportCode(from))} ${arrow} ${escapeHtml(airportCode(to))}</b><br>${formatKm(p.distance)}`,
    }
  })

  return { arcs, points: [...airports.values()].map((a) => point(a, 'other')) }
}

/** Most arcs drawn at once. More is slow on weak or software-only GPUs. */
export const MAX_ARCS = 300

/**
 * Keeps the `max` heaviest arcs (most airlines first; ties keep their
 * order) and only the points those arcs touch, plus the origin.
 */
export function capArcs(data: GlobeData, max = MAX_ARCS): GlobeData & { totalArcs: number } {
  const totalArcs = data.arcs.length
  if (totalArcs <= max) return { ...data, totalArcs }
  const arcs = [...data.arcs].sort((a, b) => b.weight - a.weight).slice(0, max)
  const used = new Set<string>()
  for (const a of arcs) {
    used.add(`${a.startLat},${a.startLng}`)
    used.add(`${a.endLat},${a.endLng}`)
  }
  const points = data.points.filter((p) => p.role === 'origin' || used.has(`${p.lat},${p.lng}`))
  return { arcs, points, totalArcs }
}
