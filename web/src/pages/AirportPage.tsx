import { createColumnHelper } from '@tanstack/react-table'
import { Link, useParams, useSearchParams } from 'react-router'
import type { Destination, Direction } from '../api/client'
import { useAirport, useAirportRoutes } from '../api/hooks'
import { DataTable } from '../components/DataTable'
import type { AppFeatures } from '../components/tableFeatures'
import { Empty, ErrorState, Loading } from '../components/States'
import { Stat } from '../components/Stat'
import { airportCode, airportPlace, airportTypeLabel, formatCount, formatKm } from '../lib/format'

const col = createColumnHelper<AppFeatures, Destination>()

// Defined once at module level, so the table sees the same array on every
// render (see DataTable).
const columns = col.columns([
  col.accessor((d) => airportCode(d.airport), {
    id: 'airport',
    header: 'Airport',
    sortFn: 'alphanumeric',
    cell: (info) => {
      const d = info.row.original
      return (
        <Link to={`/airports/${airportCode(d.airport)}`}>
          <span className="code">{airportCode(d.airport)}</span> {d.airport.name}
        </Link>
      )
    },
  }),
  col.accessor((d) => airportPlace(d.airport), { id: 'place', header: 'City', sortFn: 'text' }),
  col.accessor('distance_km', {
    header: 'Distance',
    sortFn: 'basic',
    cell: (info) => formatKm(info.getValue()),
  }),
  col.accessor((d) => d.airlines.length, {
    id: 'airlines',
    header: 'Airlines',
    sortFn: 'basic',
    cell: (info) => (
      <ul className="inline-list">
        {info.row.original.airlines.map((l, i) => (
          <li key={`${l.id}-${i}`}>
            <Link to={`/airlines/${l.id}`}>{l.iata ?? l.name}</Link>
            {l.codeshare && <span className="tag" title="Codeshare">CS</span>}
            {l.stops > 0 && <span className="tag">{l.stops} stop</span>}
          </li>
        ))}
      </ul>
    ),
  }),
])

const getRowId = (d: Destination) => d.airport.ident

/** Airport (`/airports/:code`): details, stats and a destinations table. */
export function AirportPage() {
  const { code = '' } = useParams()
  const [params, setParams] = useSearchParams()
  const direction: Direction = params.get('direction') === 'in' ? 'in' : 'out'
  const airport = useAirport(code)
  const routes = useAirportRoutes(code, direction)

  if (airport.isPending) return <Loading label="Loading airport…" />
  if (airport.isError) return <ErrorState error={airport.error} />

  const a = airport.data
  return (
    <div className="page">
      <header className="page-header">
        <p className="eyebrow">{airportTypeLabel[a.type]}</p>
        <h1>
          <span className="code">{airportCode(a)}</span> {a.name}
        </h1>
        <p className="muted">
          {a.municipality ? `${a.municipality}, ` : ''}
          {a.country.name}
          {a.region_code ? ` (${a.region_code})` : ''} ·{' '}
          <Link to={`/?airport=${airportCode(a)}`}>Show on globe</Link>
        </p>
      </header>

      <dl className="facts">
        <div>
          <dt>ICAO</dt>
          <dd className="code">{a.icao ?? '–'}</dd>
        </div>
        <div>
          <dt>Ident</dt>
          <dd className="code">{a.ident}</dd>
        </div>
        <div>
          <dt>Elevation</dt>
          <dd>{a.elevation_ft === null ? '–' : `${formatCount(a.elevation_ft)} ft`}</dd>
        </div>
        <div>
          <dt>Scheduled service</dt>
          <dd>{a.scheduled_service ? 'Yes' : 'No'}</dd>
        </div>
      </dl>

      <section className="stats" aria-label="Statistics">
        <Stat label="Routes out" value={a.stats.routes_out} />
        <Stat label="Routes in" value={a.stats.routes_in} />
        <Stat label="Destinations" value={a.stats.destinations} />
        <Stat label="Airlines" value={a.stats.airlines} />
      </section>

      <section>
        <div className="section-header">
          <h2>{direction === 'out' ? 'Destinations' : 'Origins'}</h2>
          <div className="toggle" role="group" aria-label="Direction">
            {(['out', 'in'] as const).map((d) => (
              <button
                key={d}
                type="button"
                aria-pressed={direction === d}
                onClick={() => setParams(d === 'out' ? {} : { direction: d }, { replace: true })}
              >
                {d === 'out' ? 'Departures' : 'Arrivals'}
              </button>
            ))}
          </div>
        </div>
        {routes.isPending ? (
          <Loading label="Loading routes…" />
        ) : routes.isError ? (
          <ErrorState error={routes.error} />
        ) : routes.data.items.length === 0 ? (
          <Empty>{direction === 'out' ? 'No routes leave this airport.' : 'No routes arrive at this airport.'}</Empty>
        ) : (
          <DataTable
            key={direction}
            label={direction === 'out' ? 'Destinations' : 'Origins'}
            data={routes.data.items}
            columns={columns}
            getRowId={getRowId}
          />
        )}
      </section>
    </div>
  )
}
