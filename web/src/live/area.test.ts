import { describe, expect, it } from 'vitest'
import { areaFromParams, areaRing, areaToParams, presetOf, streamUrl } from './area'
import { distanceM } from './geo'

const q = (s: string) => new URLSearchParams(s)

describe('area', () => {
  it('reads the page URL, falling back to the world or the default radius', () => {
    expect(areaFromParams(q(''))).toBeNull()
    expect(areaFromParams(q('lat=32&lon=34.9&r=500'))).toEqual({ lat: 32, lon: 34.9, radiusKm: 500 })
    expect(areaFromParams(q('lat=32&lon=34.9'))).toEqual({ lat: 32, lon: 34.9, radiusKm: 1000 })
    expect(areaFromParams(q('lat=32&lon=34.9&r=49'))?.radiusKm).toBe(1000)
    expect(areaFromParams(q('lat=32&lon=34.9&r=1.5'))?.radiusKm).toBe(1000)
    for (const bad of ['lat=32', 'lon=34', 'lat=91&lon=0', 'lat=0&lon=181', 'lat=x&lon=0', 'lat=&lon=0']) {
      expect(areaFromParams(q(bad))).toBeNull()
    }
  })

  it('writes the page URL and the stream URL, rounded to 0.01°', () => {
    expect(areaToParams(null).toString()).toBe('')
    const a = { lat: 31.81234, lon: -0.12999, radiusKm: 250 }
    expect(areaToParams(a).toString()).toBe('lat=31.81&lon=-0.13&r=250')
    expect(areaFromParams(areaToParams(a))).toEqual({ lat: 31.81, lon: -0.13, radiusKm: 250 })
    expect(streamUrl(null)).toBe('/api/v1/live/stream')
    expect(streamUrl(a)).toBe('/api/v1/live/stream?lat=31.81&lon=-0.13&radius_km=250')
  })

  it('names the preset an area matches', () => {
    expect(presetOf(null)?.id).toBe('world')
    expect(presetOf({ lat: 50, lon: 10, radiusKm: 500 })?.id).toBe('europe')
    expect(presetOf({ lat: 50.5, lon: 10, radiusKm: 500 })).toBeUndefined()
  })

  it('draws a closed ring at the radius, continuous across the antimeridian', () => {
    const area = { lat: -17, lon: 179.5, radiusKm: 500 }
    const ring = areaRing(area, 64)
    expect(ring).toHaveLength(65)
    for (const p of ring) expect(distanceM(area, p) / 1000).toBeCloseTo(500, 0)
    expect(ring[0].lat).toBeCloseTo(ring[64].lat, 6)
    expect(ring[0].lon).toBeCloseTo(ring[64].lon, 6)
    for (let i = 1; i < ring.length; i++) expect(Math.abs(ring[i].lon - ring[i - 1].lon)).toBeLessThan(10)
  })
})
