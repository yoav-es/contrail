import { useEffect, useState } from 'react'
import type { LiveSnapshot, LiveStatus } from '../api/client'
import { DEFAULT_GAP_S, medianGap } from './geo'

// The Live page's data source: one EventSource (Server-Sent Events) on
// /api/v1/live/stream. The server pushes a `status` event after every poll
// and every 60 s, and a full `snapshot` after every poll (never a diff).
//
// EventSource is the browser's built-in SSE client. It reconnects by
// itself after a network error (readyState goes back to CONNECTING); we
// only show that as "reconnecting". After a non-200 answer (e.g. 503, too
// many clients) it gives up for good (readyState CLOSED), so then we open
// a new one ourselves after a pause.

export type Connection = 'connecting' | 'open' | 'reconnecting'

export interface LiveStream {
  snapshot: LiveSnapshot | null
  status: LiveStatus | null
  connection: Connection
  /**
   * Browser clock minus server clock, in ms, measured when the last
   * snapshot arrived. "Server now" is `Date.now() - clockOffsetMs`, so a
   * laptop clock that is a minute off doesn't break "N s ago" or the
   * extrapolation.
   */
  clockOffsetMs: number
  /** The median gap between the last snapshots, seconds (60 until known). */
  gapS: number
  /**
   * False between a URL change and the new stream's first snapshot: the
   * snapshot shown is still the previous stream's (another area). It is
   * kept, not cleared, so the globe never flashes empty.
   */
  snapshotIsCurrent: boolean
}

export const STREAM_URL = '/api/v1/live/stream'
/** How long to wait before reopening a stream the browser gave up on. */
export const REOPEN_DELAY_MS = 10_000
const GAPS_KEPT = 5

export interface LiveStreamState {
  snapshot: LiveSnapshot | null
  status: LiveStatus | null
  connection: Connection
  clockOffsetMs: number
  gaps: number[]
  /** The stream URL the snapshot came from. */
  snapshotUrl?: string
}

const initial: LiveStreamState = { snapshot: null, status: null, connection: 'connecting', clockOffsetMs: 0, gaps: [] }

/** Parses an event's JSON payload; a malformed frame is ignored, not fatal. */
function parse<T>(event: Event): T | null {
  try {
    return JSON.parse((event as MessageEvent<string>).data) as T
  } catch {
    return null
  }
}

/** A new snapshot: keep it and learn the gap since the previous one. */
export function withSnapshot(state: LiveStreamState, snapshot: LiveSnapshot, receivedAtMs: number): LiveStreamState {
  const prev = state.snapshot
  const gapS = prev ? (Date.parse(snapshot.as_of) - Date.parse(prev.as_of)) / 1000 : 0
  // Same poll again (e.g. after a reconnect): not a new gap.
  const gaps = prev && prev.poll_id !== snapshot.poll_id && gapS > 0 ? [...state.gaps, gapS].slice(-GAPS_KEPT) : state.gaps
  return { ...state, snapshot, gaps, clockOffsetMs: receivedAtMs - Date.parse(snapshot.as_of) }
}

export function useLiveStream(url = STREAM_URL): LiveStream {
  const [state, setState] = useState<LiveStreamState>(initial)

  useEffect(() => {
    if (typeof EventSource === 'undefined') return // very old browser: nothing to do
    let source: EventSource | null = null
    let reopenTimer: ReturnType<typeof setTimeout> | undefined
    // `cancelled` guards against events that arrive after unmount: the
    // cleanup function below runs when the component goes away.
    let cancelled = false

    const onStatus = (e: Event) => {
      const status = parse<LiveStatus>(e)
      if (status) setState((s) => ({ ...s, status }))
    }
    const onSnapshot = (e: Event) => {
      const snapshot = parse<LiveSnapshot>(e)
      // setState with a function: React passes the latest state, so two
      // events in a row never overwrite each other with a stale copy.
      if (snapshot) setState((s) => ({ ...withSnapshot(s, snapshot, Date.now()), snapshotUrl: url }))
    }

    const open = () => {
      const es = new EventSource(url)
      source = es
      es.addEventListener('status', onStatus)
      es.addEventListener('snapshot', onSnapshot)
      es.onopen = () => setState((s) => ({ ...s, connection: 'open' }))
      es.onerror = () => {
        if (cancelled) return
        setState((s) => ({ ...s, connection: 'reconnecting' }))
        if (es.readyState === EventSource.CLOSED) {
          es.close()
          reopenTimer = setTimeout(open, REOPEN_DELAY_MS)
        }
      }
    }
    open()

    return () => {
      cancelled = true
      clearTimeout(reopenTimer)
      source?.close()
    }
  }, [url])

  return {
    snapshot: state.snapshot,
    status: state.status,
    connection: state.connection,
    clockOffsetMs: state.clockOffsetMs,
    gapS: state.gaps.length ? medianGap(state.gaps) : DEFAULT_GAP_S,
    snapshotIsCurrent: state.snapshot !== null && state.snapshotUrl === url,
  }
}
