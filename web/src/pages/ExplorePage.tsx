import { useMemo } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useAirportRoutes } from '../api/hooks'
import { AirportSearch } from '../components/AirportSearch'
import { Globe } from '../components/globe/Globe'
import { destinationArcs, type GlobeData } from '../components/globe/arcs'
import { Empty, ErrorState, Loading } from '../components/States'
import { airportCode, airportPlace, formatKm } from '../lib/format'

const noData: GlobeData = { arcs: [], points: [] }

/**
 * Explore (`/`): a globe and an airport search. The selected airport lives
 * in the URL (`/?airport=TLV`), so the view can be bookmarked and shared,
 * and the back button works.
 */
export function ExplorePage() {
  const [params, setParams] = useSearchParams()
  const code = params.get('airport')
  const routes = useAirportRoutes(code)
  const select = (next: string) => setParams({ airport: next })

  // useMemo: recompute the arcs only when the response changes, not on
  // every render. The globe compares by reference, so this also avoids
  // redrawing it.
  const globeData = useMemo(
    () => (routes.data ? destinationArcs(routes.data.airport, routes.data.items) : noData),
    [routes.data],
  )
  const origin = routes.data?.airport
  const focus = useMemo(() => (origin ? { lat: origin.location.lat, lng: origin.location.lon } : null), [origin])

  return (
    <div className="explore">
      <Globe className="explore-globe" data={globeData} focus={focus} onPointClick={(p) => select(p.code)} />
      <aside className="panel explore-panel" aria-label="Airport routes">
        <AirportSearch onSelect={(a) => select(airportCode(a))} />
        {code === null ? (
          <p className="muted">Search for an airport to see where you can fly from it.</p>
        ) : routes.isPending ? (
          <Loading label="Loading routes…" />
        ) : routes.isError ? (
          <ErrorState error={routes.error} />
        ) : (
          <>
            <header className="panel-header">
              <h1>
                <span className="code">{airportCode(routes.data.airport)}</span> {routes.data.airport.name}
              </h1>
              <p className="muted">
                {airportPlace(routes.data.airport)} ·{' '}
                <Link to={`/airports/${airportCode(routes.data.airport)}`}>Airport details</Link>
              </p>
            </header>
            {routes.data.items.length === 0 ? (
              <Empty>No routes leave this airport in the dataset.</Empty>
            ) : (
              <>
                <h2 className="panel-subtitle">{routes.data.items.length} destinations</h2>
                <ul className="destination-list" aria-label="Destinations">
                  {routes.data.items.map((d) => (
                    <li key={d.airport.ident}>
                      <button type="button" onClick={() => select(airportCode(d.airport))}>
                        <span className="code">{airportCode(d.airport)}</span>
                        <span className="destination-name">{d.airport.municipality ?? d.airport.name}</span>
                        <span className="muted">{formatKm(d.distance_km)}</span>
                        <span className="muted" title={d.airlines.map((l) => l.name).join(', ')}>
                          {d.airlines.length} {d.airlines.length === 1 ? 'airline' : 'airlines'}
                        </span>
                      </button>
                    </li>
                  ))}
                </ul>
              </>
            )}
          </>
        )}
      </aside>
    </div>
  )
}
