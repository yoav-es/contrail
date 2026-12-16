import { createColumnHelper } from '@tanstack/react-table'
import { useMemo } from 'react'
import { Link, useParams } from 'react-router'
import type { AirportSummary, Route } from '../api/client'
import { useAirline, useAirlineRoutes } from '../api/hooks'
import { DataTable } from '../components/DataTable'
import type { AppFeatures } from '../components/tableFeatures'
import { Globe } from '../components/globe/Globe'
import { networkArcs } from '../components/globe/arcs'
import { Empty, ErrorState, Loading } from '../components/States'
import { Stat } from '../components/Stat'
import { airportCode, formatKm } from '../lib/format'

const airportCell = (a: AirportSummary) => (
  <Link to={`/airports/${airportCode(a)}`} title={a.name}>
    <span className="code">{airportCode(a)}</span> {a.municipality ?? a.name}
  </Link>
)

const col = createColumnHelper<AppFeatures, Route>()
const columns = col.columns([
  col.accessor((r) => airportCode(r.src), { id: 'from', header: 'From', sortFn: 'alphanumeric', cell: (i) => airportCell(i.row.original.src) }),
  col.accessor((r) => airportCode(r.dst), { id: 'to', header: 'To', sortFn: 'alphanumeric', cell: (i) => airportCell(i.row.original.dst) }),
  col.accessor('distance_km', { header: 'Distance', sortFn: 'basic', cell: (i) => formatKm(i.getValue()) }),
  col.accessor('stops', { header: 'Stops', sortFn: 'basic' }),
  col.accessor('codeshare', { header: 'Codeshare', sortFn: 'basic', cell: (i) => (i.getValue() ? 'Yes' : 'No') }),
  col.accessor((r) => r.equipment.join(' '), {
    id: 'equipment',
    header: 'Aircraft',
    enableSorting: false,
    cell: (i) => <span className="code">{i.getValue() || '–'}</span>,
  }),
])

/** Airline (`/airlines/:id`): details, stats, its network on a globe, routes. */
export function AirlinePage() {
  const { id: raw = '' } = useParams()
  const id = /^\d+$/.test(raw) ? Number(raw) : NaN
  const airline = useAirline(id)
  const routes = useAirlineRoutes(id)
  const network = useMemo(() => networkArcs(routes.data?.items ?? []), [routes.data])

  if (Number.isNaN(id) || id < 1) {
    return <ErrorState error={new Error(`"${raw}" is not a valid airline id.`)} title="Invalid airline" />
  }
  if (airline.isPending) return <Loading label="Loading airline…" />
  if (airline.isError) return <ErrorState error={airline.error} />

  const a = airline.data
  return (
    <div className="page">
      <header className="page-header">
        <p className="eyebrow">{a.active ? 'Active airline' : 'Inactive airline'}</p>
        <h1>{a.name}</h1>
        <p className="muted">
          {[a.iata && `IATA ${a.iata}`, a.icao && `ICAO ${a.icao}`, a.callsign && `Callsign ${a.callsign}`, a.country?.name]
            .filter(Boolean)
            .join(' · ') || 'No codes or country on record'}
        </p>
      </header>

      <section className="stats" aria-label="Statistics">
        <Stat label="Routes" value={a.stats.routes} />
        <Stat label="Airports" value={a.stats.airports} />
        <Stat label="Countries" value={a.stats.countries} />
      </section>

      <section>
        <h2>Network</h2>
        {routes.isPending ? (
          <Loading label="Loading routes…" />
        ) : routes.isError ? (
          <ErrorState error={routes.error} />
        ) : routes.data.items.length === 0 ? (
          <Empty>This airline has no routes in the dataset.</Empty>
        ) : (
          <>
            <Globe className="network-globe" data={network} />
            <p className="muted">
              {routes.data.items.length} routes drawn as {network.arcs.length} arcs (one per airport pair).
            </p>
            <h2>Routes</h2>
            <DataTable label="Routes" data={routes.data.items} columns={columns} pageSize={100} />
          </>
        )}
      </section>
    </div>
  )
}
