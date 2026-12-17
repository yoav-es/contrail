import { describe, expect, it } from 'vitest'
import type { LiveAircraft } from '../api/client'
import {
  altitudeBand,
  destinationPoint,
  distanceM,
  EARTH_RADIUS_M,
  extrapolate,
  extrapolationCap,
  initialBearing,
  medianGap,
  normaliseLon,
} from './geo'

const quarter = (Math.PI / 2) * EARTH_RADIUS_M // a quarter of a great circle
const oneDegree = (Math.PI / 180) * EARTH_RADIUS_M // ~111.2 km

describe('destinationPoint (the direct formula)', () => {
  it('goes north along a meridian', () => {
    const p = destinationPoint({ lat: 10, lon: 20 }, 0, oneDegree)
    expect(p.lat).toBeCloseTo(11, 9)
    expect(p.lon).toBeCloseTo(20, 9)
  })

  it('goes east along the equator: a quarter turn is 90° of longitude', () => {
    const p = destinationPoint({ lat: 0, lon: 0 }, 90, quarter)
    expect(p.lat).toBeCloseTo(0, 9)
    expect(p.lon).toBeCloseTo(90, 9)
  })

  it('heading east from 60°N curves south (a great circle, not a parallel)', () => {
    const p = destinationPoint({ lat: 60, lon: 0 }, 90, 1_000_000)
    expect(p.lat).toBeLessThan(60)
    expect(p.lon).toBeGreaterThan(0)
  })

  it('crosses the antimeridian and keeps the longitude in range', () => {
    const p = destinationPoint({ lat: 0, lon: 179.5 }, 90, oneDegree)
    expect(p.lon).toBeCloseTo(-179.5, 9)
  })

  it('crosses a pole', () => {
    const p = destinationPoint({ lat: 89, lon: 0 }, 0, 2 * oneDegree)
    expect(p.lat).toBeCloseTo(89, 9)
    expect(Math.abs(p.lon)).toBeCloseTo(180, 9)
  })

  it('round-trips with distance and bearing', () => {
    const from = { lat: 32.01, lon: 34.89 } // near TLV
    const to = destinationPoint(from, 293, 3_600_000)
    expect(distanceM(from, to)).toBeCloseTo(3_600_000, 3)
    expect(initialBearing(from, to)).toBeCloseTo(293, 9)
  })

  it('does not move for a zero distance', () => {
    expect(destinationPoint({ lat: 5, lon: 6 }, 123, 0)).toEqual({ lat: 5, lon: 6 })
  })
})

describe('normaliseLon', () => {
  it('wraps into [-180, 180)', () => {
    expect(normaliseLon(190)).toBe(-170)
    expect(normaliseLon(-190)).toBe(170)
    expect(normaliseLon(540)).toBe(-180)
    expect(normaliseLon(45)).toBe(45)
  })
})

describe('the extrapolation cap', () => {
  it('is the median of the gaps, 60 s until known', () => {
    expect(medianGap([])).toBe(60)
    expect(medianGap([5, 5, 300])).toBe(5)
    expect(medianGap([60, 180])).toBe(120)
    expect(medianGap([0, -3])).toBe(60)
  })

  it('is min(2 × gap, 600 s)', () => {
    expect(extrapolationCap(60)).toBe(120)
    expect(extrapolationCap(180)).toBe(360)
    expect(extrapolationCap(400)).toBe(600)
  })
})

describe('extrapolate', () => {
  const t0 = Date.parse('2026-12-17T12:00:00Z')
  const plane = (extra: Partial<LiveAircraft> = {}) => ({
    location: { lat: 0, lon: 0 },
    on_ground: false,
    velocity_ms: 250,
    heading_deg: 90,
    last_seen: new Date(t0).toISOString(),
    ...extra,
  })

  it('moves velocity × elapsed along the heading', () => {
    const p = extrapolate(plane(), t0 + 40_000, 120)
    expect(distanceM({ lat: 0, lon: 0 }, p)).toBeCloseTo(250 * 40, 3)
    expect(p.lat).toBeCloseTo(0, 9)
    expect(p.lon).toBeGreaterThan(0)
  })

  it('stops at the cap', () => {
    const capped = extrapolate(plane(), t0 + 3_600_000, 120)
    expect(distanceM({ lat: 0, lon: 0 }, capped)).toBeCloseTo(250 * 120, 3)
  })

  it('never moves backwards when the clock is behind the fix', () => {
    expect(extrapolate(plane(), t0 - 10_000, 120)).toEqual({ lat: 0, lon: 0 })
  })

  it.each([
    ['on the ground', { on_ground: true }],
    ['with no velocity', { velocity_ms: null }],
    ['with no heading', { heading_deg: null }],
    ['standing still', { velocity_ms: 0 }],
  ])('leaves an aircraft %s where it was reported', (_, extra) => {
    expect(extrapolate(plane(extra), t0 + 60_000, 120)).toEqual({ lat: 0, lon: 0 })
  })
})

describe('altitudeBand', () => {
  it.each([
    [{ on_ground: true, altitude_m: 10_000 }, 'ground'],
    [{ on_ground: false, altitude_m: null }, 'unknown'],
    [{ on_ground: false, altitude_m: 2999 }, 'low'],
    [{ on_ground: false, altitude_m: 3000 }, 'mid'],
    [{ on_ground: false, altitude_m: 8000 }, 'mid'],
    [{ on_ground: false, altitude_m: 8001 }, 'high'],
  ] as const)('%o is %s', (a, band) => {
    expect(altitudeBand(a)).toBe(band)
  })
})
