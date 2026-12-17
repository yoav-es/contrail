import type { LiveStatus } from '../../api/client'
import { formatAgo } from '../../live/format'
import type { Connection } from '../../live/useLiveStream'
import { useNow } from '../../lib/useNow'

const stateLabel: Record<LiveStatus['state'], string> = {
  live: 'Live',
  delayed: 'Delayed',
  down: 'Down',
  no_data: 'No data',
}

interface Props {
  status: LiveStatus | null
  connection: Connection
  /** Browser clock minus server clock (ms). */
  clockOffsetMs: number
}

/**
 * The feed's health at a glance: state, source, "Simulated", how long ago
 * the last successful poll was (ticking locally every second), and the
 * stream's own connection state.
 */
export function StatusBadge({ status, connection, clockOffsetMs }: Props) {
  const now = useNow()
  const state = status?.state ?? 'no_data'
  const ago = status?.last_success_at ? (now - clockOffsetMs - Date.parse(status.last_success_at)) / 1000 : null

  return (
    // role="status": screen readers announce changes politely.
    <div className="live-badge" role="status" aria-label="Live feed status">
      <span className={`live-state live-state-${state}`}>
        <span aria-hidden="true" className="live-dot" />
        {stateLabel[state]}
      </span>
      {status?.source && <span className="code">{status.source}</span>}
      {status?.simulated && <span className="tag">Simulated</span>}
      {ago !== null && <span className="muted">Updated {formatAgo(ago)}</span>}
      {connection === 'reconnecting' && <span className="live-reconnecting">Reconnecting…</span>}
      {connection === 'connecting' && <span className="muted">Connecting…</span>}
    </div>
  )
}
