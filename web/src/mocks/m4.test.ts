import { describe, expect, it } from 'vitest'
import type { Connections, CountryStats, DistanceHistogram, NetworkAirport, TopAirport } from '../api/client'
import { handle } from './handlers'

// The mock must return the numbers in docs/specs/connections.md and
// docs/specs/stats-cache.md, so the UI is built against realistic data.

async function get<T>(path: string): Promise<{ status: number; body: T }> {
  const res = handle('GET', new URL(`http://localhost/api/v1${path}`))
  return { status: res.status, body: (await res.json()) as T }
}

const code = (a: { iata: string | null; ident: string }) => a.iata ?? a.ident
const pathOf = (i: Connections['items'][number]) => [code(i.legs[0].src), ...i.legs.map((l) => code(l.dst))].join('-')

describe('mock /connections', () => {
  it('returns the spec table for TLV→JFK with two stops', async () => {
    const { body } = await get<Connections>('/connections?from=TLV&to=JFK&max_stops=2')
    expect(body.direct_distance_km).toBe(9136.9)
    expect(body.items.map((i) => [pathOf(i), i.total_distance_km, i.detour_factor, i.stops])).toEqual([
      ['TLV-JFK', 9136.9, 1, 0],
      ['TLV-LHR-JFK', 9147.7, 1.001, 1],
      ['TLV-FRA-JFK', 9161.5, 1.003, 1],
      ['TLV-FRA-LHR-JFK', 9166.6, 1.003, 2],
      ['TLV-IST-JFK', 9211.5, 1.008, 1],
      ['TLV-FRA-IST-JFK', 12843.3, 1.406, 2],
      ['TLV-DXB-JFK', 13155.3, 1.44, 1],
      ['TLV-DXB-LHR-JFK', 13192.7, 1.444, 2],
    ])
    const tlvFra = body.items[2].legs[0]
    expect(tlvFra.airlines.map((a) => [a.name, a.codeshare])).toEqual([
      ['El Al Israel Airlines', true],
      ['Lufthansa', false],
    ])
  })

  it('applies max_stops, max_detour and same_airline', async () => {
    const one = await get<Connections>('/connections?from=TLV&to=JFK')
    expect(one.body.items.map(pathOf)).toEqual(['TLV-JFK', 'TLV-LHR-JFK', 'TLV-FRA-JFK', 'TLV-IST-JFK', 'TLV-DXB-JFK'])
    const zero = await get<Connections>('/connections?from=tlv&to=KJFK&max_stops=0')
    expect(zero.body.items.map(pathOf)).toEqual(['TLV-JFK'])
    expect(zero.body.items[0].legs[0].airlines.map((a) => a.iata)).toEqual(['LY'])
    const wide = await get<Connections>('/connections?from=TLV&to=JFK&max_stops=2&max_detour=3')
    expect(wide.body.items).toHaveLength(9)
    expect(wide.body.items[8]).toMatchObject({ total_distance_km: 20119.7, detour_factor: 2.202 })
    const same = await get<Connections>('/connections?from=TLV&to=JFK&max_stops=2&same_airline=true')
    expect(same.body.items.map((i) => [pathOf(i), i.legs.map((l) => l.airlines.map((a) => a.iata).join())])).toEqual([
      ['TLV-JFK', ['LY']],
      ['TLV-LHR-JFK', ['BA', 'BA']],
      ['TLV-FRA-JFK', ['LH', 'LH']],
      ['TLV-FRA-IST-JFK', ['LH', 'LH', 'LH']],
      ['TLV-DXB-JFK', ['EK', 'EK']],
    ])
    expect(same.body.items[3].legs[2].airlines[0].stops).toBe(1)
  })

  it('returns empty results and errors as specified', async () => {
    expect((await get<Connections>('/connections?from=LLHZ&to=JFK')).body.items).toEqual([])
    expect((await get('/connections?from=TLV&to=LLBG')).status).toBe(400)
    expect((await get('/connections?from=XXX&to=JFK')).status).toBe(404)
    expect((await get('/connections?from=TLV&to=JFK&max_stops=3')).status).toBe(400)
    expect((await get('/connections?from=TLV')).status).toBe(400)
  })
})

describe('mock /stats', () => {
  const codes = (items: { airport: { iata: string | null; ident: string } }[]) => items.map((i) => code(i.airport))

  it('ranks top airports by each measure', async () => {
    const routes = await get<{ items: TopAirport[] }>('/stats/airports/top')
    expect(codes(routes.body.items)).toEqual(['TLV', 'LHR', 'FRA', 'DXB', 'JFK', 'LGW', 'CDG', 'ETM', 'IST'])
    expect(routes.body.items.map((i) => i.routes)).toEqual([10, 5, 4, 3, 2, 1, 1, 1, 1])
    const airlines = await get<{ items: TopAirport[] }>('/stats/airports/top?by=airlines')
    expect(codes(airlines.body.items)).toEqual(['TLV', 'LHR', 'JFK', 'FRA', 'LGW', 'CDG', 'ETM', 'IST', 'DXB'])
    const dest = await get<{ items: TopAirport[] }>('/stats/airports/top?by=destinations')
    expect(codes(dest.body.items)).toEqual(['TLV', 'FRA', 'LHR', 'DXB', 'JFK', 'LGW', 'CDG', 'ETM', 'IST'])
    expect(codes((await get<{ items: TopAirport[] }>('/stats/airports/top?limit=3')).body.items)).toEqual([
      'TLV',
      'LHR',
      'FRA',
    ])
    expect((await get('/stats/airports/top?by=nope')).status).toBe(400)
  })

  it('builds the distance histogram', async () => {
    const { body } = await get<DistanceHistogram>('/stats/routes/distance-histogram?bucket_km=500')
    expect(body.items).toHaveLength(23)
    expect(body.items[22]).toEqual({ from_km: 11000, to_km: 11500, routes: 1 })
    const nonZero = Object.fromEntries(body.items.filter((b) => b.routes > 0).map((b) => [b.from_km, b.routes]))
    expect(nonZero).toEqual({
      0: 4, 500: 1, 1000: 1, 1500: 1, 2000: 2, 2500: 3, 3000: 2, 3500: 5, 5500: 4, 6000: 1, 8000: 1, 9000: 2, 11000: 1,
    })
    expect(body.summary).toEqual({ routes: 28, median_km: 3425, p90_km: 8374, max_km: 11021.8 })
    expect((await get('/stats/routes/distance-histogram?bucket_km=300')).status).toBe(400)
  })

  it('ranks countries by each measure', async () => {
    const pick = async (by: string) =>
      (await get<{ items: CountryStats[] }>(`/stats/countries?by=${by}`)).body.items.map((i) => [i.country.code, i[by as 'routes']])
    expect(await pick('routes')).toEqual([['IL', 11], ['GB', 6], ['DE', 4], ['AE', 3], ['US', 2], ['FR', 1], ['TR', 1]])
    expect(await pick('airports')).toEqual([['IL', 3], ['GB', 2], ['AE', 1], ['DE', 1], ['FR', 1], ['TR', 1], ['US', 1]])
    expect(await pick('airlines')).toEqual([['IL', 2], ['AE', 1], ['DE', 1], ['GB', 1]])
  })

  it('lists the network overview', async () => {
    const { body } = await get<{ items: NetworkAirport[] }>('/stats/network')
    expect(body.items.map((i) => [code(i.airport), i.routes])).toEqual([
      ['TLV', 18], ['LHR', 10], ['JFK', 7], ['FRA', 6], ['DXB', 5], ['CDG', 3], ['ETM', 3], ['IST', 3], ['LGW', 1],
    ])
  })
})
