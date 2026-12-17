import { useEffect } from 'react'
import type { LiveAircraft } from '../../api/client'
import {
  formatAgo,
  formatAltitude,
  formatHeading,
  formatKnots,
  formatSpeed,
  formatVerticalRate,
} from '../../live/format'
import { useNow } from '../../lib/useNow'

interface Props {
  /** The latest values seen for the selected aircraft. */
  aircraft: LiveAircraft
  /** False once it is missing from the snapshot ("no longer reported"). */
  reported: boolean
  clockOffsetMs: number
  /** Track status line, e.g. "Track: 118 points (2 h)". */
  trackNote?: string
  onClose: () => void
}

/** Details of the selected aircraft. Closes with the button or Escape. */
export function AircraftPanel({ aircraft: a, reported, clockOffsetMs, trackNote, onClose }: Props) {
  const now = useNow()
  const lastSeen = (now - clockOffsetMs - Date.parse(a.last_seen)) / 1000

  // A document-wide key listener while the panel is open; the cleanup
  // removes it when the panel closes (or onClose changes).
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [onClose])

  const facts: [string, string][] = [
    ['ICAO 24-bit address', a.icao24],
    ['Source', a.source],
    ['Altitude', formatAltitude(a.altitude_m)],
    ['Speed', a.velocity_ms === null ? '–' : `${formatSpeed(a.velocity_ms)} (${formatKnots(a.velocity_ms)})`],
    ['Heading', formatHeading(a.heading_deg)],
    ['Vertical rate', formatVerticalRate(a.vertical_rate_ms)],
    ['On ground', a.on_ground ? 'Yes' : 'No'],
    ['Last seen', formatAgo(lastSeen)],
  ]

  return (
    <section className="live-panel" aria-labelledby="live-panel-title">
      <header className="live-panel-header">
        <h2 id="live-panel-title" className="code">
          {a.callsign ?? a.icao24}
        </h2>
        <button type="button" className="button button-small" onClick={onClose} aria-label="Close details">
          Close
        </button>
      </header>
      {!reported && (
        <p className="live-gone" role="note">
          No longer reported. Showing the last known values.
        </p>
      )}
      <dl className="live-facts">
        {facts.map(([label, value]) => (
          <div key={label}>
            <dt>{label}</dt>
            <dd>{value}</dd>
          </div>
        ))}
      </dl>
      {trackNote && <p className="muted live-track-note">{trackNote}</p>}
    </section>
  )
}
