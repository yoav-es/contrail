import { useMemo } from 'react'
import { useSearchParams } from 'react-router'
import type { BucketKm, CountriesBy, TopAirportsBy } from '../api/client'
import { useCountryStats, useDistanceHistogram, useTopAirports } from '../api/hooks'
import { DistanceHistogramChart } from '../components/charts/DistanceHistogramChart'
import { RankedBarChart, type RankedRow } from '../components/charts/RankedBarChart'
import { Stat } from '../components/Stat'
import { Empty, ErrorState, Loading } from '../components/States'
import { Toggle } from '../components/Toggle'
import { airportCode, formatKm } from '../lib/format'

const airportMeasures = [
  { value: 'routes', label: 'Routes' },
  { value: 'destinations', label: 'Destinations' },
  { value: 'airlines', label: 'Airlines' },
] as const satisfies readonly { value: TopAirportsBy; label: string }[]

const countryMeasures = [
  { value: 'routes', label: 'Routes' },
  { value: 'airports', label: 'Airports' },
  { value: 'airlines', label: 'Airlines' },
] as const satisfies readonly { value: CountriesBy; label: string }[]

const buckets = [
  { value: 250, label: '250 km' },
  { value: 500, label: '500 km' },
  { value: 1000, label: '1,000 km' },
  { value: 2000, label: '2,000 km' },
] as const satisfies readonly { value: BucketKm; label: string }[]

/** Reads an option from the URL, falling back to the API's default. */
function pick<T extends string | number>(raw: string | null, options: readonly { value: T; label: string }[], fallback: T) {
  return options.find((o) => String(o.value) === raw)?.value ?? fallback
}

const labelOf = <T,>(options: readonly { value: T; label: string }[], v: T) => options.find((o) => o.value === v)!.label

/**
 * Stats (`/stats`): network-wide charts. The switches live in the URL
 * (`?airports_by=airlines&countries_by=airports&bucket_km=1000`), like
 * the Explore page's selected airport.
 */
export function StatsPage() {
  const [params, setParams] = useSearchParams()
  const airportsBy = pick(params.get('airports_by'), airportMeasures, 'routes')
  const countriesBy = pick(params.get('countries_by'), countryMeasures, 'routes')
  const bucketKm = pick(params.get('bucket_km'), buckets, 500)

  const set = (key: string, value: string | number, fallback: string | number) => {
    const next = new URLSearchParams(params)
    if (value === fallback) next.delete(key)
    else next.set(key, String(value))
    setParams(next, { replace: true })
  }

  const topAirports = useTopAirports(airportsBy)
  const histogram = useDistanceHistogram(bucketKm)
  const countries = useCountryStats(countriesBy)

  const airportData = topAirports.data
  const airportRows = useMemo<RankedRow[]>(
    () =>
      airportData?.items.map((i) => ({
        id: i.airport.ident,
        tick: airportCode(i.airport),
        name: i.airport.name,
        value: i[airportData.by],
        href: `/airports/${airportCode(i.airport)}`,
      })) ?? [],
    [airportData],
  )
  // There is no country page yet, so country bars don't link anywhere.
  const countryData = countries.data
  const countryRows = useMemo<RankedRow[]>(
    () =>
      countryData?.items.map((i) => ({
        id: i.country.code,
        tick: i.country.code,
        name: i.country.name,
        value: i[countryData.by],
      })) ?? [],
    [countryData],
  )

  return (
    <div className="page">
      <header className="page-header">
        <p className="eyebrow">Network</p>
        <h1>Stats</h1>
        <p className="muted">The whole route network at a glance (OpenFlights routes, ~2014).</p>
      </header>

      <section aria-labelledby="top-airports">
        <div className="section-header">
          <h2 id="top-airports">Busiest airports by {labelOf(airportMeasures, airportsBy).toLowerCase()}</h2>
          <Toggle
            label="Rank airports by"
            options={airportMeasures}
            value={airportsBy}
            onChange={(v) => set('airports_by', v, 'routes')}
          />
        </div>
        {topAirports.isPending ? (
          <Loading label="Loading airports…" />
        ) : topAirports.isError ? (
          <ErrorState error={topAirports.error} />
        ) : airportRows.length === 0 ? (
          <Empty>No airports have routes in the dataset.</Empty>
        ) : (
          <RankedBarChart rows={airportRows} measure={labelOf(airportMeasures, topAirports.data.by)} entity="Airport" />
        )}
      </section>

      <section aria-labelledby="distances">
        <div className="section-header">
          <h2 id="distances">Route distances</h2>
          <Toggle label="Band width" options={buckets} value={bucketKm} onChange={(v) => set('bucket_km', v, 500)} />
        </div>
        {histogram.isPending ? (
          <Loading label="Loading distances…" />
        ) : histogram.isError ? (
          <ErrorState error={histogram.error} />
        ) : histogram.data.summary.routes === 0 ? (
          <Empty>There are no routes in the dataset.</Empty>
        ) : (
          <>
            <div className="stats" aria-label="Distance summary">
              <Stat label="Routes" value={histogram.data.summary.routes} />
              <KmStat label="Median" km={histogram.data.summary.median_km} />
              <KmStat label="90th percentile" km={histogram.data.summary.p90_km} />
              <KmStat label="Longest" km={histogram.data.summary.max_km} />
            </div>
            <DistanceHistogramChart data={histogram.data} />
          </>
        )}
      </section>

      <section aria-labelledby="countries">
        <div className="section-header">
          <h2 id="countries">Top countries by {labelOf(countryMeasures, countriesBy).toLowerCase()}</h2>
          <Toggle
            label="Rank countries by"
            options={countryMeasures}
            value={countriesBy}
            onChange={(v) => set('countries_by', v, 'routes')}
          />
        </div>
        {countries.isPending ? (
          <Loading label="Loading countries…" />
        ) : countries.isError ? (
          <ErrorState error={countries.error} />
        ) : countryRows.length === 0 ? (
          <Empty>No countries to show.</Empty>
        ) : (
          <RankedBarChart rows={countryRows} measure={labelOf(countryMeasures, countries.data.by)} entity="Country" />
        )}
      </section>
    </div>
  )
}

function KmStat({ label, km }: { label: string; km: number | null }) {
  return (
    <div className="stat">
      <span className="stat-value">{km === null ? '–' : formatKm(km)}</span>
      <span className="stat-label">{label}</span>
    </div>
  )
}
