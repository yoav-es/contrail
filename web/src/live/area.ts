import { destinationPoint, type LatLon } from './geo'
import { STREAM_URL } from './useLiveStream'

// The Live page's area (docs/specs/live-ui.md §2a): a centre and a radius.
// The poller collects the whole world; each visitor looks at one area of
// it, and the API filters the stream for them. `null` means the world.

export interface Area extends LatLon {
  radiusKm: number
}

export const RADII_KM = [250, 500, 1000, 2000] as const
export const DEFAULT_RADIUS_KM = 1000
/** The API's bounds for radius_km. */
const MIN_RADIUS_KM = 50
const MAX_RADIUS_KM = 5000

export interface Preset {
  id: string
  label: string
  centre: LatLon | null // null: the whole world
}

export const PRESETS: readonly Preset[] = [
  { id: 'world', label: 'World', centre: null },
  { id: 'europe', label: 'Europe', centre: { lat: 50, lon: 10 } },
  { id: 'middle-east', label: 'Middle East', centre: { lat: 29, lon: 45 } },
  { id: 'north-america', label: 'North America', centre: { lat: 40, lon: -95 } },
  { id: 'east-asia', label: 'East Asia', centre: { lat: 32, lon: 120 } },
  { id: 'israel', label: 'Israel', centre: { lat: 31.8, lon: 35 } },
]

/** Reads the area from the page URL (`?lat=&lon=&r=`); anything invalid is the world. */
export function areaFromParams(params: URLSearchParams): Area | null {
  const lat = num(params.get('lat'))
  const lon = num(params.get('lon'))
  if (lat === null || lon === null || Math.abs(lat) > 90 || Math.abs(lon) > 180) return null
  const r = num(params.get('r'))
  const radiusKm = r !== null && Number.isInteger(r) && r >= MIN_RADIUS_KM && r <= MAX_RADIUS_KM ? r : DEFAULT_RADIUS_KM
  return { lat, lon, radiusKm }
}

/** The page URL's query for an area: empty for the world. Rounded to 0.01° (~1 km). */
export function areaToParams(area: Area | null): URLSearchParams {
  const p = new URLSearchParams()
  if (area) {
    p.set('lat', round2(area.lat))
    p.set('lon', round2(area.lon))
    p.set('r', String(area.radiusKm))
  }
  return p
}

/** The stream URL for an area; the API's names differ from the page's short ones. */
export function streamUrl(area: Area | null): string {
  if (!area) return STREAM_URL
  const p = new URLSearchParams({ lat: round2(area.lat), lon: round2(area.lon), radius_km: String(area.radiusKm) })
  return `${STREAM_URL}?${p}`
}

/** The preset whose centre is this area's, if any (for the selector's state). */
export function presetOf(area: Area | null): Preset | undefined {
  return PRESETS.find((p) =>
    p.centre === null ? area === null : area !== null && p.centre.lat === area.lat && p.centre.lon === area.lon,
  )
}

/**
 * The area's edge as a closed ring of points, for drawing on the globe.
 * Longitudes are unwrapped (they may leave [-180, 180]) so neighbours never
 * jump by 360°: a ring across the antimeridian would otherwise be drawn
 * the long way round.
 */
export function areaRing(area: Area, steps = 96): LatLon[] {
  const ring: LatLon[] = []
  for (let i = 0; i <= steps; i++) {
    const p = destinationPoint(area, (360 * i) / steps, area.radiusKm * 1000)
    const prev = ring.at(-1)
    if (prev) p.lon += 360 * Math.round((prev.lon - p.lon) / 360)
    ring.push(p)
  }
  return ring
}

function num(s: string | null): number | null {
  if (s === null || s.trim() === '') return null
  const n = Number(s)
  return Number.isFinite(n) ? n : null
}

const round2 = (n: number) => String(Math.round(n * 100) / 100)
