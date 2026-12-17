import type { LiveAircraft, LiveHistory, LiveSnapshot, LiveStatus, LiveTrack } from '../api/client'
import { destinationPoint, distanceM, initialBearing, type LatLon } from '../live/geo'
import { badRequest, intParam, json, notFound } from './shared'

// A made-up moving fleet for the Live page in mock mode and in tests.
// Every position is a pure function of time, so a snapshot, the stream and
// a track all agree with each other without any shared state.
// None of it is real data: icao24s start with "f0", callsigns are DMY###.

interface FakePlane {
  icao24: string
  callsign: string | null
  start: LatLon
  bearing: number
  /** Ground speed, m/s (0 = parked). */
  speed: number
  altitude: number | null
  /** Seconds the last fix is older than the poll. */
  lag: number
}

/** One mock poll every 5 s in the stream. */
export const MOCK_POLL_MS = 5000
/** Each plane flies this far along its great circle, then starts over. */
const LOOP_M = 1_500_000

const centres: LatLon[] = [
  { lat: 32.0, lon: 34.9 }, // eastern Mediterranean
  { lat: 48.5, lon: 8.0 }, // central Europe
  { lat: 40.5, lon: -74.0 }, // US east coast
  { lat: 25.2, lon: 55.4 }, // Gulf
]

export const fleet: FakePlane[] = Array.from({ length: 36 }, (_, i) => {
  const c = centres[i % centres.length]
  const parked = i % 9 === 4
  return {
    icao24: `f0${(0x1000 + i * 37).toString(16).padStart(4, '0')}`,
    callsign: i % 11 === 7 ? null : `DMY${String(100 + i)}`,
    start: { lat: c.lat + ((i * 1.7) % 6) - 3, lon: c.lon + ((i * 2.3) % 8) - 4 },
    bearing: (i * 47) % 360,
    speed: parked ? 0 : 120 + ((i * 13) % 140),
    altitude: parked ? 0 : i % 13 === 5 ? null : 500 + ((i * 1370) % 11500),
    lag: (i * 7) % 30,
  }
})

/** Where a plane is at time `t` (epoch ms), and its heading there. */
function fix(p: FakePlane, t: number): { at: LatLon; heading: number } {
  if (p.speed === 0) return { at: p.start, heading: p.bearing }
  const d = ((p.speed * t) / 1000) % LOOP_M
  const at = destinationPoint(p.start, p.bearing, d)
  // The heading changes along a great circle: aim at a point just ahead.
  const ahead = destinationPoint(p.start, p.bearing, d + 1000)
  return { at, heading: initialBearing(at, ahead) }
}

const iso = (t: number) => new Date(t).toISOString()
const pollAt = (nowMs: number) => Math.floor(nowMs / MOCK_POLL_MS) * MOCK_POLL_MS

function aircraftAt(p: FakePlane, polledAt: number): LiveAircraft {
  const seen = polledAt - p.lag * 1000
  const { at, heading } = fix(p, seen)
  const ground = p.speed === 0
  return {
    icao24: p.icao24,
    source: 'replay',
    callsign: p.callsign,
    origin_country: null,
    location: { lat: Math.round(at.lat * 1e5) / 1e5, lon: Math.round(at.lon * 1e5) / 1e5 },
    altitude_m: p.altitude,
    velocity_ms: ground ? 0 : p.speed,
    // A few planes report no heading (they are drawn pointing north).
    heading_deg: p.icao24.endsWith('3') ? null : (Math.round(heading * 10) / 10) % 360,
    vertical_rate_ms: ground ? 0 : ((p.lag % 5) - 2) * 2.5,
    on_ground: ground,
    last_seen: iso(seen),
    age_s: p.lag,
  }
}

/** The area filter of /live/stream and /live/snapshot (spec §2a), or null for none. */
export interface MockArea extends LatLon {
  radiusM: number
}

export function mockSnapshot(nowMs = Date.now(), area: MockArea | null = null): LiveSnapshot {
  const polledAt = pollAt(nowMs)
  return {
    poll_id: polledAt / MOCK_POLL_MS,
    as_of: iso(polledAt),
    source: 'replay',
    simulated: true,
    truncated: false,
    items: fleet.map((p) => aircraftAt(p, polledAt)).filter((a) => !area || distanceM(area, a.location) <= area.radiusM),
  }
}

export function mockStatus(nowMs = Date.now()): LiveStatus {
  const polledAt = pollAt(nowMs)
  return {
    state: 'live',
    source: 'replay',
    simulated: true,
    last_poll_at: iso(polledAt),
    last_success_at: iso(polledAt),
    staleness_s: Math.floor((nowMs - polledAt) / 1000),
    aircraft: fleet.length,
    polls_last_hour: 60,
    failures_last_hour: 9,
  }
}

/** One poll a minute over the window; every 11th rate-limited, 17th an error. */
export function mockHistory(windowS: number, nowMs = Date.now()): LiveHistory {
  const end = Math.floor(nowMs / 60_000) * 60_000
  const items: LiveHistory['items'] = []
  for (let t = end - windowS * 1000 + 60_000; t <= end; t += 60_000) {
    const n = t / 60_000
    const status = n % 17 === 0 ? 'error' : n % 11 === 0 ? 'rate_limited' : 'ok'
    items.push({ at: iso(t), source: 'replay', status, aircraft: status === 'ok' ? 30 + (n % 7) : 0 })
  }
  return { window_s: windowS, items }
}

/** One point a minute (plus the latest fix) over the last `sinceS`. */
export function mockTrack(icao24: string, sinceS: number, nowMs = Date.now()): LiveTrack | null {
  const p = fleet.find((f) => f.icao24 === icao24)
  if (!p) return null
  const latest = aircraftAt(p, pollAt(nowMs))
  const last = Date.parse(latest.last_seen)
  const points: LiveTrack['points'] = []
  for (let t = last - sinceS * 1000; t < last; t += 60_000) {
    // Stay on the current leg of the loop, so the path doesn't jump back.
    if (p.speed > 0 && Math.floor((p.speed * t) / 1000 / LOOP_M) !== Math.floor((p.speed * last) / 1000 / LOOP_M)) continue
    const { at, heading } = fix(p, t)
    points.push({ at: iso(t), location: at, altitude_m: p.altitude, velocity_ms: p.speed, heading_deg: heading, on_ground: p.speed === 0 })
  }
  const { location, altitude_m, velocity_ms, heading_deg, on_ground } = latest
  points.push({ at: latest.last_seen, location, altitude_m, velocity_ms, heading_deg, on_ground })
  return { icao24, source: 'replay', callsign: p.callsign, truncated: false, points }
}

const sseEvent = (event: string, data: unknown, id?: number | null) =>
  `${id != null ? `id: ${id}\n` : ''}event: ${event}\ndata: ${JSON.stringify(data)}\n\n`

/**
 * /live/stream as a real text/event-stream body: `retry`, `status` and
 * `snapshot` on connect, then both again every `MOCK_POLL_MS`.
 */
export function mockStream(area: MockArea | null = null): Response {
  let timer: ReturnType<typeof setInterval> | undefined
  const encoder = new TextEncoder()
  const body = new ReadableStream<Uint8Array>({
    start(controller) {
      const push = () => {
        const now = Date.now()
        const snapshot = mockSnapshot(now, area)
        controller.enqueue(encoder.encode(sseEvent('status', mockStatus(now)) + sseEvent('snapshot', snapshot, snapshot.poll_id)))
      }
      controller.enqueue(encoder.encode('retry: 5000\n\n'))
      push()
      timer = setInterval(push, MOCK_POLL_MS)
    },
    cancel() {
      clearInterval(timer)
    },
  })
  return new Response(body, { headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store' } })
}

/** Answers /live/* paths (without the /api/v1 prefix). */
export function handleLive(path: string, params: URLSearchParams): Response {
  if (path === '/live/status') return json(mockStatus())
  if (path === '/live/snapshot' || path === '/live/stream') {
    const area = areaParam(params)
    if (area instanceof Response) return area
    return path === '/live/snapshot' ? json(mockSnapshot(Date.now(), area)) : mockStream(area)
  }
  if (path === '/live/history') {
    const windowS = intParam(params, 'window_s', 3600, 300, 86400)
    return windowS instanceof Response ? windowS : json(mockHistory(windowS))
  }
  const m = path.match(/^\/live\/aircraft\/([^/]+)\/track$/)
  if (m) {
    const icao24 = decodeURIComponent(m[1])
    if (!/^[0-9a-fA-F]{6}$/.test(icao24)) return badRequest('icao24 must be 6 hex digits')
    const sinceS = intParam(params, 'since_s', 7200, 60, 172800)
    if (sinceS instanceof Response) return sinceS
    const track = mockTrack(icao24.toLowerCase(), sinceS)
    return track ? json(track) : notFound(`no positions for ${icao24.toLowerCase()} in the window`)
  }
  return notFound(`no mock for ${path}`)
}

/** lat, lon and radius_km, validated like the API (a subset of its 400s). */
function areaParam(params: URLSearchParams): MockArea | null | Response {
  if (!params.has('lat') && !params.has('lon')) {
    return params.has('radius_km') ? badRequest('radius_km needs lat and lon') : null
  }
  if (params.has('bbox')) return badRequest("bbox can't be combined with lat/lon")
  const lat = Number(params.get('lat') ?? 'x')
  const lon = Number(params.get('lon') ?? 'x')
  if (!Number.isFinite(lat) || !Number.isFinite(lon) || Math.abs(lat) > 90 || Math.abs(lon) > 180) {
    return badRequest('lat and lon must both be given, in range')
  }
  const km = intParam(params, 'radius_km', 1000, 50, 5000)
  return km instanceof Response ? km : { lat, lon, radiusM: km * 1000 }
}
