import { describe, expect, it } from 'vitest'
import type { AirportSummary, Destination, Route } from '../../api/client'
import { destinationArcs, itineraryArcs, networkArcs, overviewPoints } from './arcs'

const airport = (ident: string, iata: string | null, lat: number, lon: number): AirportSummary => ({
  ident,
  iata,
  name: `${ident} Airport`,
  type: 'large_airport',
  municipality: null,
  country_code: 'XX',
  location: { lat, lon },
})

const TLV = airport('LLBG', 'TLV', 32, 34.9)
const LHR = airport('EGLL', 'LHR', 51.5, -0.5)
const JFK = airport('KJFK', 'JFK', 40.6, -73.8)
const HZ = airport('LLHZ', null, 32.2, 34.8)

const route = (src: AirportSummary, dst: AirportSummary, extra: Partial<Route> = {}): Route => ({
  src,
  dst,
  distance_km: 1000,
  codeshare: false,
  stops: 0,
  equipment: [],
  ...extra,
})

const airline = (id: number, name: string) => ({ id, name, iata: null, codeshare: false, stops: 0, equipment: [] })

describe('destinationArcs', () => {
  const items: Destination[] = [
    { airport: LHR, distance_km: 3593.1, airlines: [airline(2, 'British Airways'), airline(1, 'El Al')] },
    { airport: HZ, distance_km: 20, airlines: [airline(9, 'Dummy <Air>')] },
  ]

  it('draws one arc per destination, from the origin, weighted by airlines', () => {
    const { arcs, points } = destinationArcs(TLV, items)
    expect(arcs.map((a) => a.id)).toEqual(['LLBG-EGLL', 'LLBG-LLHZ'])
    expect(arcs[0]).toMatchObject({ startLat: 32, startLng: 34.9, endLat: 51.5, endLng: -0.5, weight: 2 })
    expect(points.map((p) => [p.code, p.role])).toEqual([
      ['TLV', 'origin'],
      ['LHR', 'other'],
      ['LLHZ', 'other'], // no IATA code: falls back to the ident
    ])
  })

  it('labels arcs with destination, distance and airlines, HTML-escaped', () => {
    const { arcs } = destinationArcs(TLV, items)
    expect(arcs[0].label).toContain('TLV → LHR')
    expect(arcs[0].label).toContain('3,593 km')
    expect(arcs[0].label).toContain('British Airways, El Al')
    expect(arcs[1].label).toContain('Dummy &#60;Air&#62;')
    expect(arcs[1].label).not.toContain('<Air>')
  })

  it('reverses arcs for arrivals', () => {
    const { arcs } = destinationArcs(TLV, items, 'in')
    expect(arcs[0]).toMatchObject({ id: 'EGLL-LLBG', startLat: 51.5, endLat: 32 })
    expect(arcs[0].label).toContain('LHR → TLV')
  })

  it('handles an airport without routes', () => {
    expect(destinationArcs(TLV, [])).toEqual({ arcs: [], points: [expect.objectContaining({ id: 'LLBG' })] })
  })
})

describe('networkArcs', () => {
  it('merges both directions of a pair into one arc', () => {
    const { arcs } = networkArcs([route(TLV, LHR), route(LHR, TLV)])
    expect(arcs).toHaveLength(1)
    expect(arcs[0].label).toContain('⇄')
    expect(arcs[0].weight).toBe(2)
  })

  it('dedupes repeated rows for the same pair and direction', () => {
    const { arcs } = networkArcs([route(TLV, JFK), route(TLV, JFK, { codeshare: true })])
    expect(arcs).toHaveLength(1)
    expect(arcs[0].weight).toBe(1)
  })

  it('draws a one-way pair in the direction flown', () => {
    // EGLL sorts before LLBG, so the pair key is EGLL-LLBG, but the only
    // route goes TLV -> LHR: the arc must start at TLV.
    const { arcs } = networkArcs([route(TLV, LHR)])
    expect(arcs[0]).toMatchObject({ id: 'EGLL-LLBG', startLat: 32, endLat: 51.5 })
    expect(arcs[0].label).toContain('TLV → LHR')
  })

  it('returns each airport once as a point', () => {
    const { arcs, points } = networkArcs([route(TLV, LHR), route(LHR, TLV), route(TLV, JFK), route(LHR, JFK)])
    expect(arcs).toHaveLength(3)
    expect(points.map((p) => p.id).sort()).toEqual(['EGLL', 'KJFK', 'LLBG'])
  })

  it('scales to a big network: arcs grow with pairs, not rows', () => {
    const hubs = Array.from({ length: 60 }, (_, i) => airport(`H${i}`, null, i, i))
    const rows = hubs.flatMap((a) => hubs.filter((b) => b !== a).map((b) => route(a, b))) // 3540 rows
    const { arcs, points } = networkArcs(rows)
    expect(arcs).toHaveLength((60 * 59) / 2)
    expect(points).toHaveLength(60)
  })

  it('returns nothing for no routes', () => {
    expect(networkArcs([])).toEqual({ arcs: [], points: [] })
  })
})

describe('itineraryArcs', () => {
  it('draws one arc per leg in order, with the origin highlighted', () => {
    const legAirline = (name: string, codeshare = false) => ({ id: 1, name, iata: null, codeshare, stops: 0 })
    const data = itineraryArcs({
      stops: 1,
      total_distance_km: 9147.7,
      detour_factor: 1.001,
      legs: [
        { src: TLV, dst: LHR, distance_km: 3593.1, airlines: [legAirline('El <Al>', true)] },
        { src: LHR, dst: JFK, distance_km: 5554.6, airlines: [legAirline('British Airways')] },
      ],
    })
    expect(data.arcs.map((a) => a.id)).toEqual(['0-LLBG-EGLL', '1-EGLL-KJFK'])
    expect(data.arcs[0].label).toContain('Leg 1: TLV → LHR')
    expect(data.arcs[0].label).toContain('El &#60;Al&#62; (codeshare)')
    expect(data.points.map((p) => [p.code, p.role])).toEqual([
      ['TLV', 'origin'],
      ['LHR', 'other'],
      ['JFK', 'other'],
    ])
  })
})

describe('overviewPoints', () => {
  it('sizes points by the square root of their routes', () => {
    const data = overviewPoints([
      { airport: TLV, routes: 16, destinations: 7 },
      { airport: LHR, routes: 4, destinations: 4 },
    ])
    expect(data.arcs).toEqual([])
    expect(data.points[0].radius).toBeCloseTo(0.9)
    expect(data.points[1].radius).toBeCloseTo(0.15 + 0.75 / 2)
    expect(data.points[0].label).toContain('16 routes · 7 destinations')
  })
})
