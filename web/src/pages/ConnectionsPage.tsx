import { useMemo } from 'react'
import { Link, useSearchParams } from 'react-router'
import type { AirportSummary, ConnectionsQuery, Itinerary } from '../api/client'
import { useConnections } from '../api/hooks'
import { AirportSearch } from '../components/AirportSearch'
import { Globe } from '../components/globe/Globe'
import { itineraryArcs, type GlobeData } from '../components/globe/arcs'
import { Empty, ErrorState, Loading } from '../components/States'
import { Toggle } from '../components/Toggle'
import { airportCode, formatKm } from '../lib/format'

const noData: GlobeData = { arcs: [], points: [] }

const stopOptions = [
  { value: 0, label: 'Direct' },
  { value: 1, label: '1 stop' },
  { value: 2, label: '2 stops' },
] as const

type MaxStops = (typeof stopOptions)[number]['value']

/** "TLV-LHR-JFK": the airport sequence, which identifies an itinerary. */
const pathKey = (i: Itinerary) => [i.legs[0].src, ...i.legs.map((l) => l.dst)].map(airportCode).join('-')

/**
 * Connections (`/connections?from=TLV&to=JFK&max_stops=1`): possible paths
 * through the route network. Everything is in the URL, including the
 * selected path (`&path=TLV-LHR-JFK`), so a result can be shared.
 */
export function ConnectionsPage() {
  const [params, setParams] = useSearchParams()
  const from = params.get('from')?.toUpperCase() ?? ''
  const to = params.get('to')?.toUpperCase() ?? ''
  const rawStops = Number(params.get('max_stops') ?? '1')
  const maxStops: MaxStops = rawStops === 0 || rawStops === 2 ? rawStops : 1
  const sameAirline = params.get('same_airline') === 'true'

  const query = useMemo<ConnectionsQuery | null>(
    () =>
      from && to
        ? { from, to, max_stops: maxStops, ...(sameAirline ? { same_airline: true } : {}) }
        : null,
    [from, to, maxStops, sameAirline],
  )
  const connections = useConnections(query)

  /** Changes some parameters; any change of the search drops the selected path. */
  const update = (changes: Record<string, string | null>) => {
    const next = new URLSearchParams(params)
    for (const [key, value] of Object.entries(changes)) {
      if (value === null) next.delete(key)
      else next.set(key, value)
    }
    if (!('path' in changes)) next.delete('path')
    setParams(next)
  }
  const pickAirport = (key: 'from' | 'to') => (a: AirportSummary) => update({ [key]: airportCode(a) })

  const items = connections.data?.items
  const selected = items?.find((i) => pathKey(i) === params.get('path')) ?? items?.[0]
  const globeData = useMemo(() => (selected ? itineraryArcs(selected) : noData), [selected])
  const origin = connections.data?.from
  const focus = useMemo(() => (origin ? { lat: origin.location.lat, lng: origin.location.lon } : null), [origin])

  return (
    <div className="explore">
      <Globe className="explore-globe" data={globeData} focus={focus} />
      <aside className="panel explore-panel" aria-label="Connections">
        <h1 className="connections-title">Connections</h1>
        <div className="connections-form">
          <AirportPicker label="From" code={from} name={connections.data?.from.name} onSelect={pickAirport('from')} />
          <AirportPicker label="To" code={to} name={connections.data?.to.name} onSelect={pickAirport('to')} />
          {from && to && (
            <button type="button" className="button button-small" onClick={() => update({ from: to, to: from })}>
              Swap
            </button>
          )}
          <div className="connections-options">
            <Toggle
              label="Maximum stops"
              options={stopOptions}
              value={maxStops}
              onChange={(v) => update({ max_stops: v === 1 ? null : String(v) })}
            />
            <label className="checkbox">
              <input
                type="checkbox"
                checked={sameAirline}
                onChange={(e) => update({ same_airline: e.target.checked ? 'true' : null })}
              />
              Same airline
            </label>
          </div>
        </div>
        <p className="note" role="note">
          The data has routes but no schedules or prices, so these are possible paths through the network, not
          bookable flights.
        </p>

        {query === null ? (
          <p className="muted">Pick two airports to see the ways between them.</p>
        ) : connections.isPending ? (
          <Loading label="Finding connections…" />
        ) : connections.isError ? (
          <ErrorState error={connections.error} />
        ) : connections.data.items.length === 0 ? (
          <Empty>
            No paths from {from} to {to} with {maxStops === 0 ? 'no stops' : `up to ${maxStops} ${maxStops === 1 ? 'stop' : 'stops'}`}
            {sameAirline ? ' on one airline' : ''}.
          </Empty>
        ) : (
          <>
            <h2 className="panel-subtitle">
              {connections.data.items.length} {connections.data.items.length === 1 ? 'path' : 'paths'} · direct{' '}
              {formatKm(connections.data.direct_distance_km)}
            </h2>
            <ol className="itinerary-list" aria-label="Itineraries">
              {connections.data.items.map((i) => (
                <ItineraryItem
                  key={pathKey(i)}
                  itinerary={i}
                  selected={i === selected}
                  onSelect={() => update({ path: pathKey(i) })}
                />
              ))}
            </ol>
          </>
        )}
      </aside>
    </div>
  )
}

function AirportPicker({
  label,
  code,
  name,
  onSelect,
}: {
  label: string
  code: string
  name?: string
  onSelect: (a: AirportSummary) => void
}) {
  return (
    <div className="connections-picker">
      <AirportSearch label={label} showLabel onSelect={onSelect} />
      {code && (
        <p className="picked">
          <span className="code">{code}</span> {name && <span className="muted">{name}</span>}
        </p>
      )}
    </div>
  )
}

function ItineraryItem({ itinerary, selected, onSelect }: { itinerary: Itinerary; selected: boolean; onSelect: () => void }) {
  const stops = itinerary.stops === 0 ? 'Direct' : `${itinerary.stops} ${itinerary.stops === 1 ? 'stop' : 'stops'}`
  return (
    <li>
      <button type="button" className="itinerary" aria-pressed={selected} onClick={onSelect}>
        <span className="itinerary-head">
          <span className="code">{pathKey(itinerary).replaceAll('-', ' → ')}</span>
          <span className="muted">{stops}</span>
        </span>
        <span className="itinerary-meta">
          {formatKm(itinerary.total_distance_km)} · detour ×{itinerary.detour_factor.toFixed(3)}
        </span>
      </button>
      {selected && (
        <ul className="leg-list" aria-label={`Legs of ${pathKey(itinerary)}`}>
          {itinerary.legs.map((leg) => (
            <li key={`${leg.src.ident}-${leg.dst.ident}`}>
              <span>
                <Link to={`/airports/${airportCode(leg.src)}`}>{airportCode(leg.src)}</Link> →{' '}
                <Link to={`/airports/${airportCode(leg.dst)}`}>{airportCode(leg.dst)}</Link>{' '}
                <span className="muted">{formatKm(leg.distance_km)}</span>
              </span>
              <ul className="inline-list">
                {leg.airlines.map((a) => (
                  <li key={a.id}>
                    <Link to={`/airlines/${a.id}`}>{a.name}</Link>
                    {a.codeshare && <span className="tag">codeshare</span>}
                    {a.stops > 0 && <span className="tag">{a.stops === 1 ? '1 stop en route' : `${a.stops} stops en route`}</span>}
                  </li>
                ))}
              </ul>
            </li>
          ))}
        </ul>
      )}
    </li>
  )
}
