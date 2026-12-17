import { keepPreviousData, useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { api, type BucketKm, type ConnectionsQuery, type CountriesBy, type Direction, type TopAirportsBy } from './client'
import { unwrap } from './errors'

// One hook per endpoint. Components never call `api` directly: they call
// these hooks, which add caching, loading/error state and cancellation.
//
// A query key is the cache key: same key, same cached response. Keys are
// arrays so that `['airport', 'TLV']` and `['airport', 'LHR']` are cached
// separately, and so the key changes (and data refetches) when a filter does.
export const queryKeys = {
  countries: ['countries'] as const,
  airportSearch: (q: string) => ['airports', 'search', q] as const,
  airport: (code: string) => ['airport', code] as const,
  airportRoutes: (code: string, direction: Direction) => ['airport', code, 'routes', direction] as const,
  airlines: (filters: AirlineFilters) => ['airlines', filters] as const,
  airline: (id: number) => ['airline', id] as const,
  airlineRoutes: (id: number) => ['airline', id, 'routes'] as const,
  connections: (q: ConnectionsQuery) => ['connections', q] as const,
  topAirports: (by: TopAirportsBy, limit: number) => ['stats', 'airports', by, limit] as const,
  distanceHistogram: (bucketKm: BucketKm) => ['stats', 'histogram', bucketKm] as const,
  countryStats: (by: CountriesBy, limit: number) => ['stats', 'countries', by, limit] as const,
  network: (limit: number) => ['stats', 'network', limit] as const,
  // The poll id is part of the key, so a new snapshot means a new key and
  // React Query fetches again: "refetch per snapshot" without timers.
  liveHistory: (pollId: number | null) => ['live', 'history', pollId] as const,
  liveTrack: (icao24: string, pollId: number | null) => ['live', 'track', icao24, pollId] as const,
}

export function useCountries() {
  return useQuery({
    queryKey: queryKeys.countries,
    queryFn: async ({ signal }) => unwrap(await api.GET('/countries', { signal })),
    staleTime: Infinity, // reference data: fetch once per session
  })
}

/** Airport search for the search box. Disabled until there is a query. */
export function useAirportSearch(q: string, limit = 8) {
  const term = q.trim()
  return useQuery({
    queryKey: queryKeys.airportSearch(term),
    queryFn: async ({ signal }) =>
      unwrap(await api.GET('/airports', { params: { query: { q: term, limit } }, signal })),
    enabled: term.length > 0,
    placeholderData: keepPreviousData, // keep old results while typing
  })
}

export function useAirport(code: string) {
  return useQuery({
    queryKey: queryKeys.airport(code),
    queryFn: async ({ signal }) =>
      unwrap(await api.GET('/airports/{code}', { params: { path: { code } }, signal })),
  })
}

export function useAirportRoutes(code: string | null, direction: Direction = 'out') {
  return useQuery({
    queryKey: queryKeys.airportRoutes(code ?? '', direction),
    queryFn: async ({ signal }) =>
      unwrap(
        await api.GET('/airports/{code}/routes', {
          params: { path: { code: code ?? '' }, query: { direction } },
          signal,
        }),
      ),
    enabled: code !== null && code !== '',
  })
}

export interface AirlineFilters {
  q?: string
  country?: string
  active?: boolean
}

/**
 * Airlines list with cursor pagination. `useInfiniteQuery` keeps every page
 * loaded so far; `fetchNextPage()` asks for the page after the last
 * `next_cursor`, and `hasNextPage` turns false when the cursor is null.
 */
export function useAirlines(filters: AirlineFilters, limit = 50) {
  return useInfiniteQuery({
    queryKey: queryKeys.airlines(filters),
    initialPageParam: undefined as string | undefined,
    queryFn: async ({ pageParam, signal }) =>
      unwrap(
        await api.GET('/airlines', {
          // A cursor carries no filters, so send them again with every page.
          params: { query: { ...filters, limit, cursor: pageParam } },
          signal,
        }),
      ),
    getNextPageParam: (lastPage) => lastPage.next_cursor ?? undefined,
    placeholderData: keepPreviousData,
  })
}

export function useAirline(id: number) {
  return useQuery({
    queryKey: queryKeys.airline(id),
    queryFn: async ({ signal }) =>
      unwrap(await api.GET('/airlines/{id}', { params: { path: { id } }, signal })),
    enabled: Number.isInteger(id) && id > 0,
  })
}

export function useAirlineRoutes(id: number) {
  return useQuery({
    queryKey: queryKeys.airlineRoutes(id),
    queryFn: async ({ signal }) =>
      unwrap(await api.GET('/airlines/{id}/routes', { params: { path: { id } }, signal })),
    enabled: Number.isInteger(id) && id > 0,
  })
}

/** Itineraries from one airport to another. Disabled until both are set. */
export function useConnections(query: ConnectionsQuery | null) {
  return useQuery({
    queryKey: queryKeys.connections(query ?? { from: '', to: '' }),
    queryFn: async ({ signal }) =>
      unwrap(await api.GET('/connections', { params: { query: query! }, signal })),
    enabled: query !== null && query.from !== '' && query.to !== '',
  })
}

// The stats hooks keep the previous result while a `by` switch loads, so
// the chart doesn't flash empty.

export function useTopAirports(by: TopAirportsBy, limit = 15) {
  return useQuery({
    queryKey: queryKeys.topAirports(by, limit),
    queryFn: async ({ signal }) =>
      unwrap(await api.GET('/stats/airports/top', { params: { query: { by, limit } }, signal })),
    placeholderData: keepPreviousData,
  })
}

export function useDistanceHistogram(bucketKm: BucketKm = 500) {
  return useQuery({
    queryKey: queryKeys.distanceHistogram(bucketKm),
    queryFn: async ({ signal }) =>
      unwrap(
        await api.GET('/stats/routes/distance-histogram', { params: { query: { bucket_km: bucketKm } }, signal }),
      ),
    placeholderData: keepPreviousData,
  })
}

export function useCountryStats(by: CountriesBy, limit = 15) {
  return useQuery({
    queryKey: queryKeys.countryStats(by, limit),
    queryFn: async ({ signal }) =>
      unwrap(await api.GET('/stats/countries', { params: { query: { by, limit } }, signal })),
    placeholderData: keepPreviousData,
  })
}

/** The busiest airports, for the globe overview. Only runs when enabled. */
export function useNetwork(enabled = true, limit = 500) {
  return useQuery({
    queryKey: queryKeys.network(limit),
    queryFn: async ({ signal }) =>
      unwrap(await api.GET('/stats/network', { params: { query: { limit } }, signal })),
    enabled,
  })
}

// ---- Live (M7). The positions themselves come from the SSE stream
// (live/useLiveStream.ts); these are the plain GET endpoints around it.

/** The last hour of polls, for the Live charts. Refetched per snapshot. */
export function useLiveHistory(pollId: number | null) {
  return useQuery({
    queryKey: queryKeys.liveHistory(pollId),
    queryFn: async ({ signal }) =>
      unwrap(await api.GET('/live/history', { params: { query: { window_s: 3600 } }, signal })),
    placeholderData: keepPreviousData, // keep the charts while the next poll loads
  })
}

/**
 * The selected aircraft's last 2 hours. Refetched per snapshot while it
 * stays selected. The previous track is kept while the next one loads,
 * but only for the same aircraft (never another plane's track).
 */
export function useLiveTrack(icao24: string | null, pollId: number | null) {
  return useQuery({
    queryKey: queryKeys.liveTrack(icao24 ?? '', pollId),
    queryFn: async ({ signal }) =>
      unwrap(
        await api.GET('/live/aircraft/{icao24}/track', {
          params: { path: { icao24: icao24 ?? '' }, query: { since_s: 7200 } },
          signal,
        }),
      ),
    enabled: icao24 !== null,
    placeholderData: (previous, previousQuery) => (previousQuery?.queryKey[2] === icao24 ? previous : undefined),
  })
}
