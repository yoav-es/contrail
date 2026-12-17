import type { LiveAircraft, LiveSnapshot, LiveStatus } from '../api/client'

// Small hand-made live payloads for tests (dummy callsigns, made-up icao24s).

export const AS_OF = '2026-12-17T12:00:00Z'

export function aircraft(icao24: string, extra: Partial<LiveAircraft> = {}): LiveAircraft {
  return {
    icao24,
    source: 'replay',
    callsign: `DUMMY${icao24.slice(-1)}`,
    origin_country: null,
    location: { lat: 32, lon: 34.8 },
    altitude_m: 10_000,
    velocity_ms: 230,
    heading_deg: 270,
    vertical_rate_ms: -2.5,
    on_ground: false,
    last_seen: '2026-12-17T11:59:40Z',
    age_s: 20,
    ...extra,
  }
}

export function snapshot(items: LiveAircraft[], extra: Partial<LiveSnapshot> = {}): LiveSnapshot {
  return { poll_id: 1, as_of: AS_OF, source: 'replay', simulated: true, truncated: false, items, ...extra }
}

export function status(extra: Partial<LiveStatus> = {}): LiveStatus {
  return {
    state: 'live',
    source: 'replay',
    simulated: true,
    last_poll_at: AS_OF,
    last_success_at: AS_OF,
    staleness_s: 0,
    aircraft: 2,
    polls_last_hour: 60,
    failures_last_hour: 0,
    ...extra,
  }
}
