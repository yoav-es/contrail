import { act, renderHook, waitFor } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { failingFetch, providersAt } from '../test/render'
import { ApiError } from './errors'
import {
  useAirlines,
  useAirport,
  useAirportRoutes,
  useAirportSearch,
  useConnections,
  useCountryStats,
  useDistanceHistogram,
  useNetwork,
  useTopAirports,
} from './hooks'

describe('API hooks (against the fixture mock)', () => {
  it('useAirport loads detail and stats', async () => {
    const { result } = renderHook(() => useAirport('tlv'), { wrapper: providersAt() })
    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(result.current.data?.stats).toEqual({ routes_out: 10, routes_in: 8, destinations: 7, airlines: 5 })
  })

  it('useAirportRoutes groups by destination in the spec order', async () => {
    const { result } = renderHook(() => useAirportRoutes('TLV'), { wrapper: providersAt() })
    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(result.current.data?.items.map((d) => d.airport.iata)).toEqual(['ETM', 'FRA', 'LHR', 'IST', 'DXB', 'CDG', 'JFK'])
  })

  it('useAirportRoutes does nothing without a code', () => {
    const fetchSpy = vi.fn()
    vi.stubGlobal('fetch', fetchSpy)
    const { result } = renderHook(() => useAirportRoutes(null), { wrapper: providersAt() })
    expect(result.current.fetchStatus).toBe('idle')
    expect(fetchSpy).not.toHaveBeenCalled()
  })

  it('useAirportSearch stays idle for a blank query', () => {
    const { result } = renderHook(() => useAirportSearch('   '), { wrapper: providersAt() })
    expect(result.current.fetchStatus).toBe('idle')
  })

  it('useAirlines follows next_cursor until it is null', async () => {
    const { result } = renderHook(() => useAirlines({}, 4), { wrapper: providersAt() })
    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(result.current.data?.pages[0].items).toHaveLength(4)
    expect(result.current.hasNextPage).toBe(true)

    await act(() => result.current.fetchNextPage())
    await waitFor(() => expect(result.current.data?.pages).toHaveLength(2))
    const names = result.current.data!.pages.flatMap((p) => p.items.map((a) => a.name))
    expect(names).toEqual([
      'El Al Israel Airlines',
      'British Airways',
      'Lufthansa',
      'Emirates',
      'Unknown Charter',
      "Sun d'Or International Airlines",
    ])
    expect(result.current.hasNextPage).toBe(false)
  })

  it('useAirlines sends filters on every page', async () => {
    const urls: string[] = []
    const real = globalThis.fetch
    vi.stubGlobal('fetch', (req: Request) => {
      urls.push(req.url)
      return real(req)
    })
    const { result } = renderHook(() => useAirlines({ active: true, country: 'IL' }, 1), { wrapper: providersAt() })
    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(urls[0]).toContain('active=true')
    expect(urls[0]).toContain('country=IL')
    expect(result.current.data?.pages[0].items.map((a) => a.name)).toEqual(['El Al Israel Airlines'])
    expect(result.current.hasNextPage).toBe(false) // Sun d'Or is inactive
  })

  it('surfaces problem+json errors as ApiError', async () => {
    const { result } = renderHook(() => useAirport('XYZ'), { wrapper: providersAt() })
    await waitFor(() => expect(result.current.isError).toBe(true))
    expect(result.current.error).toBeInstanceOf(ApiError)
    expect((result.current.error as ApiError).status).toBe(404)
    expect(result.current.error?.message).toBe('airport "XYZ" not found')
  })

  it('surfaces server errors', async () => {
    vi.stubGlobal('fetch', failingFetch(503, 'database unavailable'))
    const { result } = renderHook(() => useAirport('TLV'), { wrapper: providersAt() })
    await waitFor(() => expect(result.current.isError).toBe(true))
    expect((result.current.error as ApiError).problem?.detail).toBe('database unavailable')
  })

  it('useConnections sends the options and stays idle without airports', async () => {
    const idle = renderHook(() => useConnections(null), { wrapper: providersAt() })
    expect(idle.result.current.fetchStatus).toBe('idle')
    const { result } = renderHook(() => useConnections({ from: 'TLV', to: 'JFK', max_stops: 0 }), {
      wrapper: providersAt(),
    })
    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(result.current.data?.items).toHaveLength(1)
    expect(result.current.data?.direct_distance_km).toBe(9136.9)
  })

  it('useConnections surfaces a 400 as ApiError', async () => {
    const { result } = renderHook(() => useConnections({ from: 'TLV', to: 'LLBG' }), { wrapper: providersAt() })
    await waitFor(() => expect(result.current.isError).toBe(true))
    expect(result.current.error).toBeInstanceOf(ApiError)
    expect((result.current.error as ApiError).status).toBe(400)
  })

  it('the stats hooks pass by, limit and bucket_km', async () => {
    const top = renderHook(() => useTopAirports('destinations', 3), { wrapper: providersAt() })
    const hist = renderHook(() => useDistanceHistogram(1000), { wrapper: providersAt() })
    const countries = renderHook(() => useCountryStats('airlines'), { wrapper: providersAt() })
    const network = renderHook(() => useNetwork(), { wrapper: providersAt() })
    await waitFor(() => expect(top.result.current.isSuccess).toBe(true))
    await waitFor(() => expect(hist.result.current.isSuccess).toBe(true))
    await waitFor(() => expect(countries.result.current.isSuccess).toBe(true))
    await waitFor(() => expect(network.result.current.isSuccess).toBe(true))
    expect(top.result.current.data?.items.map((i) => i.airport.iata)).toEqual(['TLV', 'FRA', 'LHR'])
    expect(hist.result.current.data?.bucket_km).toBe(1000)
    expect(countries.result.current.data?.items.map((i) => i.country.code)).toEqual(['IL', 'AE', 'DE', 'GB'])
    expect(network.result.current.data?.items[0].routes).toBe(18)
  })
})
