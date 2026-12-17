import { describe, expect, it } from 'vitest'
import type { LiveAircraft, LiveHistoryItem } from '../api/client'
import { aircraftSeries, altitudeHistogram, pollHealth } from './chartData'

const at = (hhmm: string) => `2026-12-17T${hhmm}:00Z`
const item = (hhmm: string, status: LiveHistoryItem['status'], aircraft = 0): LiveHistoryItem => ({
  at: at(hhmm),
  source: 'replay',
  status,
  aircraft,
})

describe('aircraftSeries', () => {
  it('keeps the ok polls, as time and count', () => {
    const series = aircraftSeries([item('11:00', 'ok', 30), item('11:01', 'error'), item('11:02', 'ok', 33)])
    expect(series).toEqual([
      { t: Date.parse(at('11:00')), aircraft: 30 },
      { t: Date.parse(at('11:02')), aircraft: 33 },
    ])
  })
})

describe('pollHealth', () => {
  const now = Date.parse('2026-12-17T12:03:20Z')

  it('has 12 clock-aligned 5-minute buckets ending with the current one', () => {
    const buckets = pollHealth([], now)
    expect(buckets).toHaveLength(12)
    expect(new Date(buckets[0].start).toISOString()).toBe('2026-12-17T11:05:00.000Z')
    expect(new Date(buckets[11].start).toISOString()).toBe('2026-12-17T12:00:00.000Z')
    expect(buckets.every((b) => b.ok + b.rate_limited + b.error === 0)).toBe(true)
  })

  it('counts polls per bucket by status and drops older ones', () => {
    const buckets = pollHealth(
      [
        item('11:00', 'ok'), // before the hour: dropped
        item('11:05', 'ok'),
        item('11:09', 'rate_limited'),
        item('12:00', 'ok'),
        item('12:01', 'error'),
        item('12:02', 'ok'),
      ],
      now,
    )
    expect(buckets[0]).toMatchObject({ ok: 1, rate_limited: 1, error: 0 })
    expect(buckets[11]).toMatchObject({ ok: 2, rate_limited: 0, error: 1 })
    expect(buckets.reduce((n, b) => n + b.ok + b.rate_limited + b.error, 0)).toBe(5)
  })
})

describe('altitudeHistogram', () => {
  const plane = (altitude_m: number | null, on_ground = false) => ({ altitude_m, on_ground }) as LiveAircraft

  it('puts "On ground" first, then 1,000 m buckets up to the highest', () => {
    const bars = altitudeHistogram([
      plane(0, true),
      plane(120, true),
      plane(-30), // below sea level: first bucket
      plane(999),
      plane(1000),
      plane(3500),
      plane(null), // airborne, unknown: no bucket
    ])
    expect(bars).toEqual([
      { label: 'On ground', count: 2, from: null },
      { label: '0–1k', count: 2, from: 0 },
      { label: '1–2k', count: 1, from: 1000 },
      { label: '2–3k', count: 0, from: 2000 },
      { label: '3–4k', count: 1, from: 3000 },
    ])
  })

  it('has just the ground bar for an empty picture', () => {
    expect(altitudeHistogram([])).toEqual([{ label: 'On ground', count: 0, from: null }])
  })
})
