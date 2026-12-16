import { formatCount } from '../lib/format'

/** One number with a label, for the stats rows on detail pages. */
export function Stat({ label, value }: { label: string; value: number }) {
  return (
    <div className="stat">
      <span className="stat-value">{formatCount(value)}</span>
      <span className="stat-label">{label}</span>
    </div>
  )
}
