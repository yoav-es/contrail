import { useCallback, useMemo, useState } from 'react'
import { useSearchParams } from 'react-router'
import type { LiveAircraft } from '../api/client'
import { useLiveHistory, useLiveTrack } from '../api/hooks'
import { AircraftPanel } from '../components/live/AircraftPanel'
import { AreaPicker } from '../components/live/AreaPicker'
import { AircraftTable } from '../components/live/AircraftTable'
import { AircraftOverTimeChart, AltitudeChart, PollHealthChart } from '../components/live/LiveCharts'
import { LiveGlobe } from '../components/live/LiveGlobe'
import { StatusBadge } from '../components/live/StatusBadge'
import { ErrorState, Loading } from '../components/States'
import { formatCount } from '../lib/format'
import { areaFromParams, areaToParams, DEFAULT_RADIUS_KM, streamUrl, type Area } from '../live/area'
import { attribution } from '../live/format'
import { bandColour, bandLabel, type AltitudeBand, type LatLon } from '../live/geo'
import { useLiveStream } from '../live/useLiveStream'

const bands: AltitudeBand[] = ['ground', 'low', 'mid', 'high', 'unknown']
const NO_AIRCRAFT: LiveAircraft[] = []

/**
 * Live (`/live`): aircraft positions pushed by the API over SSE, drawn on
 * the globe and listed in a table, with the feed's health and charts.
 */
export function LivePage() {
  // The area lives in the URL (?lat=&lon=&r=), so it can be shared and Back
  // works; the stream is reopened with the API's filter when it changes.
  const [params, setParams] = useSearchParams()
  const area = useMemo(() => areaFromParams(params), [params])
  const setArea = useCallback((a: Area | null) => setParams(areaToParams(a)), [setParams])
  const pickPoint = useCallback(
    (p: LatLon) => setParams((prev) => areaToParams({ ...p, radiusKm: areaFromParams(prev)?.radiusKm ?? DEFAULT_RADIUS_KM })),
    [setParams],
  )

  const { snapshot, status, connection, clockOffsetMs, gapS, snapshotIsCurrent } = useLiveStream(streamUrl(area))
  const aircraft = snapshot?.items ?? NO_AIRCRAFT
  const pollId = snapshot?.poll_id ?? null

  const [selected, setSelected] = useState<string | null>(null)
  const [lastKnown, setLastKnown] = useState<LiveAircraft | null>(null)
  const current = selected ? aircraft.find((a) => a.icao24 === selected) : undefined
  // "Adjusting state while rendering" (a React idiom): remember the newest
  // values of the selected aircraft, so the panel can still show them once
  // it drops out of the snapshot. React re-renders at once, before painting.
  if (current && current !== lastKnown) setLastKnown(current)
  const shown = current ?? (lastKnown?.icao24 === selected ? lastKnown : null)

  // useCallback keeps the same function between renders, so the globe's
  // click listener and the panel's Escape listener aren't re-attached.
  const close = useCallback(() => setSelected(null), [])
  const select = useCallback((icao24: string) => setSelected(icao24), [])

  const history = useLiveHistory(pollId)
  const track = useLiveTrack(selected, pollId)
  const credit = attribution(snapshot?.source ?? status?.source ?? null)
  const chartNow = snapshot ? Date.parse(snapshot.as_of) : Date.parse(history.data?.items.at(-1)?.at ?? '') || 0

  const trackNote = !selected
    ? undefined
    : track.data
      ? `Track: ${formatCount(track.data.points.length)} positions in the last 2 h${track.data.truncated ? ' (thinned)' : ''}.`
      : track.isError
        ? 'No track in the last 2 h.'
        : 'Loading track…'

  return (
    <div className="live">
      <div className="live-top">
        <div className="live-globe-wrap">
          <LiveGlobe
            className="live-globe"
            aircraft={aircraft}
            selected={selected}
            track={track.data?.points ?? null}
            gapS={gapS}
            clockOffsetMs={clockOffsetMs}
            onSelect={select}
            area={area}
            onPickPoint={pickPoint}
          />
          {credit && (
            <p className="live-credit">
              {credit.href ? (
                <a href={credit.href} target="_blank" rel="noreferrer">
                  {credit.text}
                </a>
              ) : (
                credit.text
              )}
            </p>
          )}
        </div>
        <aside className="panel live-side" aria-label="Live details">
          <h1 className="visually-hidden">Live</h1>
          <StatusBadge status={status} connection={connection} clockOffsetMs={clockOffsetMs} />
          <AreaPicker area={area} onChange={setArea} />
          <p className="muted live-count">
            {!snapshot
              ? 'Waiting for the first picture…'
              : !snapshotIsCurrent
                ? 'Loading area…' // the previous area's picture is still drawn
                : `${formatCount(aircraft.length)} aircraft${area ? ' in this area' : ''}${snapshot.truncated ? ' (the nearest 10,000; more are tracked)' : ''}`}
          </p>
          {selected && shown ? (
            <AircraftPanel
              key={selected}
              aircraft={shown}
              reported={current !== undefined}
              clockOffsetMs={clockOffsetMs}
              trackNote={trackNote}
              onClose={close}
            />
          ) : (
            <p className="muted">Click a plane on the globe or a row in the table for details.</p>
          )}
          <ul className="live-legend" aria-label="Altitude colours">
            {bands.map((b) => (
              <li key={b}>
                <span aria-hidden="true" className="live-swatch" style={{ background: bandColour[b] }} />
                {bandLabel[b]}
              </li>
            ))}
          </ul>
        </aside>
      </div>

      <div className="page live-below">
        <section aria-labelledby="live-aircraft">
          <h2 id="live-aircraft">Aircraft</h2>
          {snapshot ? (
            <AircraftTable aircraft={aircraft} selected={selected} onSelect={select} />
          ) : (
            <Loading label="Waiting for the live stream…" />
          )}
        </section>

        <section aria-labelledby="live-charts">
          <h2 id="live-charts">Charts</h2>
          <div className="live-charts">
            {history.isPending ? (
              <Loading label="Loading poll history…" />
            ) : history.isError ? (
              <ErrorState error={history.error} />
            ) : (
              <>
                <AircraftOverTimeChart items={history.data.items} nowMs={chartNow} />
                <PollHealthChart items={history.data.items} nowMs={chartNow} />
              </>
            )}
            <AltitudeChart aircraft={aircraft} />
          </div>
        </section>
      </div>
    </div>
  )
}
