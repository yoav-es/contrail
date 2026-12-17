import type { LiveAircraft, LiveHistoryItem } from '../api/client'

// Pure functions from API data to chart rows (tested in chartData.test.ts).

export interface AircraftPoint {
  /** Epoch ms of the poll. */
  t: number
  aircraft: number
}

/** Chart 1: aircraft per successful poll, oldest first. */
export function aircraftSeries(items: readonly LiveHistoryItem[]): AircraftPoint[] {
  return items.filter((i) => i.status === 'ok').map((i) => ({ t: Date.parse(i.at), aircraft: i.aircraft }))
}

export const BUCKET_MS = 5 * 60 * 1000
export const HOUR_MS = 60 * 60 * 1000

export interface HealthBucket {
  /** Epoch ms where the 5-minute bucket starts. */
  start: number
  ok: number
  rate_limited: number
  error: number
}

/**
 * Chart 2: polls per 5-minute bucket by status, over the hour before
 * `nowMs`. Buckets are aligned to the clock (:00, :05, …) and empty ones
 * are kept, so the time axis has no gaps.
 */
export function pollHealth(items: readonly LiveHistoryItem[], nowMs: number): HealthBucket[] {
  const last = Math.floor(nowMs / BUCKET_MS) * BUCKET_MS
  const first = last - HOUR_MS + BUCKET_MS // 12 buckets, the last one is the current one
  const buckets: HealthBucket[] = []
  for (let start = first; start <= last; start += BUCKET_MS) buckets.push({ start, ok: 0, rate_limited: 0, error: 0 })
  for (const item of items) {
    const i = Math.floor((Date.parse(item.at) - first) / BUCKET_MS)
    if (i >= 0 && i < buckets.length) buckets[i][item.status]++
  }
  return buckets
}

export const ALTITUDE_BUCKET_M = 1000

export interface AltitudeBar {
  label: string
  count: number
  /** Lower edge in metres; null for the "On ground" bar. */
  from: number | null
}

/**
 * Chart 3: the current aircraft in 1,000 m altitude buckets, with "On
 * ground" as its own first bar. Airborne aircraft with no altitude are left
 * out (they have no bucket); altitudes below 0 (barometric, near sea
 * level) count in the first bucket. Empty buckets up to the highest are
 * kept so the x axis is continuous.
 */
export function altitudeHistogram(aircraft: readonly LiveAircraft[]): AltitudeBar[] {
  let ground = 0
  const counts: number[] = []
  for (const a of aircraft) {
    if (a.on_ground) ground++
    else if (a.altitude_m !== null) {
      const i = Math.max(0, Math.floor(a.altitude_m / ALTITUDE_BUCKET_M))
      counts[i] = (counts[i] ?? 0) + 1
    }
  }
  const bars: AltitudeBar[] = [{ label: 'On ground', count: ground, from: null }]
  for (let i = 0; i < counts.length; i++) {
    bars.push({ label: `${i}–${i + 1}k`, count: counts[i] ?? 0, from: i * ALTITUDE_BUCKET_M })
  }
  return bars
}
