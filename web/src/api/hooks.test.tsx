import { act, renderHook, waitFor } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { failingFetch, providersAt } from '../test/render'
import { ApiError } from './errors'
import { useAirlines, useAirport, useAirportRoutes, useAirportSearch } from './hooks'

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
})
