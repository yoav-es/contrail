import { Link, useNavigate } from 'react-router'
import { Bar, BarChart, CartesianGrid, LabelList, Tooltip, XAxis, YAxis } from 'recharts'
import { formatCount } from '../../lib/format'
import { useElementSize } from '../../lib/useElementSize'
import { chartTheme, MAX_BAR_PX, type TooltipProps } from './theme'

export interface RankedRow {
  id: string
  /** Short label on the axis, e.g. "TLV". */
  tick: string
  /** Full name for the tooltip and the table. */
  name: string
  value: number
  /** Page the bar links to, if there is one. */
  href?: string
}

interface Props {
  rows: RankedRow[]
  /** What the value counts, e.g. "Routes". */
  measure: string
  /** Header of the first table column, e.g. "Airport". */
  entity: string
}

const ROW_PX = 30
const FALLBACK_WIDTH = 640 // before the first measure, and in jsdom (no layout)

/**
 * Horizontal bars, highest first: one series, so one colour and no legend.
 * Bars with an `href` open that page on click. Below the chart, a data
 * table (collapsed) gives the same numbers, with real links, to keyboard
 * and screen-reader users.
 */
export function RankedBarChart({ rows, measure, entity }: Props) {
  const [ref, size] = useElementSize<HTMLDivElement>()
  const navigate = useNavigate()
  const width = size.width || FALLBACK_WIDTH
  const height = rows.length * ROW_PX + 40
  const top = rows[0]

  return (
    <>
      <div ref={ref} className="chart">
        <p className="visually-hidden">
          {top ? `Bar chart of ${measure.toLowerCase()}, ${rows.length} bars. Highest: ${top.name}, ${formatCount(top.value)}.` : ''}
        </p>
        <BarChart
          width={width}
          height={height}
          data={rows}
          layout="vertical"
          margin={{ top: 4, right: 48, bottom: 20, left: 4 }}
          barCategoryGap={4}
        >
          <CartesianGrid horizontal={false} stroke={chartTheme.grid} />
          <XAxis
            type="number"
            allowDecimals={false}
            stroke={chartTheme.grid}
            tick={{ fill: chartTheme.axis, fontSize: chartTheme.fontSize }}
            tickFormatter={(v: number) => formatCount(v)}
            label={{ value: measure, position: 'insideBottom', offset: -12, fill: chartTheme.axis, fontSize: chartTheme.fontSize }}
          />
          <YAxis
            type="category"
            dataKey="tick"
            width={56}
            stroke={chartTheme.grid}
            tick={{ fill: chartTheme.label, fontSize: chartTheme.fontSize, fontFamily: 'ui-monospace, Consolas, monospace' }}
            interval={0}
          />
          <Tooltip cursor={{ fill: 'rgba(244, 184, 96, 0.08)' }} content={(p) => <RankedTooltip {...p} measure={measure} />} />
          <Bar
            dataKey="value"
            name={measure}
            fill={chartTheme.bar}
            maxBarSize={MAX_BAR_PX}
            radius={[0, 4, 4, 0]}
            isAnimationActive={false}
            cursor="pointer"
            onClick={(_, index) => {
              const href = rows[index]?.href
              if (href) void navigate(href)
            }}
          >
            <LabelList dataKey="value" position="right" fill={chartTheme.label} fontSize={chartTheme.fontSize} />
          </Bar>
        </BarChart>
      </div>
      <details className="chart-data">
        <summary>Data table</summary>
        <table className="data-table">
          <thead>
            <tr>
              <th scope="col">{entity}</th>
              <th scope="col">{measure}</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r.id}>
                <td>
                  <span className="code">{r.tick}</span> {r.href ? <Link to={r.href}>{r.name}</Link> : r.name}
                </td>
                <td>{formatCount(r.value)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </details>
    </>
  )
}

function RankedTooltip({ active, payload, measure }: TooltipProps & { measure: string }) {
  const row = payload?.[0]?.payload as RankedRow | undefined
  if (!active || !row) return null
  return (
    <div className="chart-tooltip">
      <strong>
        <span className="code">{row.tick}</span> {row.name}
      </strong>
      <br />
      {measure}: {formatCount(row.value)}
    </div>
  )
}
