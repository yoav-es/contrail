import type { LiveAircraft } from '../api/client'

// Pure maths for the Live page: where an aircraft is "now", between two
// polls. No React and no three.js, so it is easy to unit-test.

/** Mean Earth radius in metres (IUGG). A sphere is plenty for drawing. */
export const EARTH_RADIUS_M = 6_371_008.8

const rad = Math.PI / 180
const deg = 180 / Math.PI

export interface LatLon {
  lat: number
  lon: number
}

/**
 * The "direct" problem on a sphere: start at `from`, fly `distanceM` metres
 * along the great circle that leaves with `bearingDeg` (clockwise from
 * north). Returns the end point, longitude normalised to [-180, 180).
 */
export function destinationPoint(from: LatLon, bearingDeg: number, distanceM: number): LatLon {
  const delta = distanceM / EARTH_RADIUS_M // angular distance
  const theta = bearingDeg * rad
  const phi1 = from.lat * rad
  const lambda1 = from.lon * rad
  const sinPhi2 = Math.sin(phi1) * Math.cos(delta) + Math.cos(phi1) * Math.sin(delta) * Math.cos(theta)
  const phi2 = Math.asin(Math.min(1, Math.max(-1, sinPhi2)))
  const lambda2 =
    lambda1 + Math.atan2(Math.sin(theta) * Math.sin(delta) * Math.cos(phi1), Math.cos(delta) - Math.sin(phi1) * sinPhi2)
  return { lat: phi2 * deg, lon: normaliseLon(lambda2 * deg) }
}

/** The bearing (clockwise from north, [0, 360)) to leave `a` for `b`. */
export function initialBearing(a: LatLon, b: LatLon): number {
  const phi1 = a.lat * rad
  const phi2 = b.lat * rad
  const dLambda = (b.lon - a.lon) * rad
  const y = Math.sin(dLambda) * Math.cos(phi2)
  const x = Math.cos(phi1) * Math.sin(phi2) - Math.sin(phi1) * Math.cos(phi2) * Math.cos(dLambda)
  return (Math.atan2(y, x) * deg + 360) % 360
}

/** Great-circle distance in metres (haversine). */
export function distanceM(a: LatLon, b: LatLon): number {
  const dPhi = (b.lat - a.lat) * rad
  const dLambda = (b.lon - a.lon) * rad
  const h = Math.sin(dPhi / 2) ** 2 + Math.cos(a.lat * rad) * Math.cos(b.lat * rad) * Math.sin(dLambda / 2) ** 2
  return 2 * EARTH_RADIUS_M * Math.asin(Math.min(1, Math.sqrt(h)))
}

export function normaliseLon(lon: number): number {
  return ((((lon + 180) % 360) + 360) % 360) - 180
}

/** Never extrapolate further than this, whatever the poll gap. */
export const MAX_EXTRAPOLATION_S = 600
/** The gap between snapshots assumed until two have arrived. */
export const DEFAULT_GAP_S = 60

/** The median of the last few gaps (seconds) between snapshots. */
export function medianGap(gapsS: readonly number[]): number {
  const usable = gapsS.filter((g) => g > 0)
  if (usable.length === 0) return DEFAULT_GAP_S
  const sorted = [...usable].sort((a, b) => a - b)
  const mid = sorted.length >> 1
  return sorted.length % 2 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2
}

/** How far ahead an aircraft may be moved: min(2 × gap, 600 s). */
export const extrapolationCap = (gapS: number) => Math.min(2 * gapS, MAX_EXTRAPOLATION_S)

type Movable = Pick<LiveAircraft, 'location' | 'on_ground' | 'velocity_ms' | 'heading_deg' | 'last_seen'>

/**
 * Where to draw an aircraft at `nowMs` (server time, epoch ms). Airborne
 * aircraft with a known speed and heading move along the great circle
 * from their last fix; everything else stays where it was reported.
 */
export function extrapolate(a: Movable, nowMs: number, capS: number): LatLon {
  const { lat, lon } = a.location
  if (a.on_ground || a.velocity_ms === null || a.heading_deg === null || a.velocity_ms <= 0) return { lat, lon }
  const elapsedS = Math.min(Math.max(0, (nowMs - Date.parse(a.last_seen)) / 1000), capS)
  if (elapsedS === 0) return { lat, lon }
  return destinationPoint({ lat, lon }, a.heading_deg, a.velocity_ms * elapsedS)
}

export type AltitudeBand = 'ground' | 'low' | 'mid' | 'high' | 'unknown'

/** The colour band of an aircraft (see live-ui.md §7). */
export function altitudeBand(a: Pick<LiveAircraft, 'on_ground' | 'altitude_m'>): AltitudeBand {
  if (a.on_ground) return 'ground'
  if (a.altitude_m === null) return 'unknown'
  if (a.altitude_m < 3000) return 'low'
  if (a.altitude_m <= 8000) return 'mid'
  return 'high'
}

export const bandColour: Record<AltitudeBand, string> = {
  ground: '#8a94a6',
  low: '#4ade80', // --ok
  mid: '#f4b860', // --accent
  high: '#60a5fa',
  unknown: '#f2f6fc',
}

export const bandLabel: Record<AltitudeBand, string> = {
  ground: 'On the ground',
  low: 'Under 3,000 m',
  mid: '3,000–8,000 m',
  high: 'Over 8,000 m',
  unknown: 'Altitude unknown',
}

/** The highlight colour of the selected aircraft (not used by any band). */
export const SELECTED_COLOUR = '#f472b6'
