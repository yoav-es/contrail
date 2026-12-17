import { useMemo } from 'react'
import { Bar, BarChart, CartesianGrid, Legend, Line, LineChart, Tooltip, XAxis, YAxis } from 'recharts'
import type { LiveAircraft, LiveHistoryItem } from '../../api/client'
import { aircraftSeries, altitudeHistogram, BUCKET_MS, HOUR_MS, pollHealth } from '../../live/chartData'
import { formatCount } from '../../lib/format'
import { useElementSize } from '../../lib/useElementSize'
import { chartTheme, MAX_BAR_PX } from '../charts/theme'

// The three Live charts. Their data comes from pure functions in
// live/chartData.ts; these components only draw.

const HEIGHT = 220
const FALLBACK_WIDTH = 480
const margin = { top: 12, right: 16, bottom: 8, left: 0 }
const axisProps = {
  stroke: chartTheme.grid,
  tick: { fill: chartTheme.axis, fontSize: chartTheme.fontSize },
} as const
const tooltipProps = {
  contentStyle: { background: chartTheme.surface, border: `1px solid ${chartTheme.grid}`, borderRadius: 8 },
  labelStyle: { color: chartTheme.label },
  itemStyle: { color: chartTheme.label },
  cursor: { fill: 'rgba(244, 184, 96, 0.08)' },
} as const

/** Poll-status colours: mirror --ok, --accent and --bad in index.css. */
const healthColours = { ok: '#4ade80', rate_limited: '#f4b860', error: '#f87171' } as const

const clock = (t: number) => new Date(t).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' })

function useChartWidth() {
  const [ref, size] = useElementSize<HTMLElement>()
  return [ref, size.width || FALLBACK_WIDTH] as const
}

export function AircraftOverTimeChart({ items, nowMs }: { items: readonly LiveHistoryItem[]; nowMs: number }) {
  const [ref, width] = useChartWidth()
  const data = useMemo(() => aircraftSeries(items), [items])
  return (
    <figure className="chart live-chart" ref={ref}>
      <figcaption>Aircraft over the last hour (all areas)</figcaption>
      <LineChart width={width} height={HEIGHT} data={data} margin={margin}>
        <CartesianGrid vertical={false} stroke={chartTheme.grid} />
        <XAxis
          {...axisProps}
          type="number"
          dataKey="t"
          domain={[nowMs - HOUR_MS, nowMs]}
          scale="time"
          tickFormatter={clock}
          allowDataOverflow
        />
        <YAxis {...axisProps} allowDecimals={false} width={44} tickFormatter={(v: number) => formatCount(v)} />
        <Tooltip {...tooltipProps} labelFormatter={(t) => clock(Number(t))} />
        <Line dataKey="aircraft" name="Aircraft" stroke={chartTheme.bar} dot={false} strokeWidth={2} isAnimationActive={false} />
      </LineChart>
      <p className="visually-hidden">
        {data.length} successful polls; latest {data.at(-1)?.aircraft ?? 0} aircraft.
      </p>
    </figure>
  )
}

export function PollHealthChart({ items, nowMs }: { items: readonly LiveHistoryItem[]; nowMs: number }) {
  const [ref, width] = useChartWidth()
  const data = useMemo(() => pollHealth(items, nowMs), [items, nowMs])
  const totals = data.reduce((t, b) => ({ ok: t.ok + b.ok, bad: t.bad + b.rate_limited + b.error }), { ok: 0, bad: 0 })
  return (
    <figure className="chart live-chart" ref={ref}>
      <figcaption>Poll health (all areas, per 5 minutes)</figcaption>
      <BarChart width={width} height={HEIGHT} data={data} margin={margin} barCategoryGap={2}>
        <CartesianGrid vertical={false} stroke={chartTheme.grid} />
        <XAxis {...axisProps} dataKey="start" tickFormatter={clock} interval={2} />
        <YAxis {...axisProps} allowDecimals={false} width={44} />
        <Tooltip
          {...tooltipProps}
          labelFormatter={(t) => `${clock(Number(t))}–${clock(Number(t) + BUCKET_MS)}`}
        />
        <Legend wrapperStyle={{ fontSize: chartTheme.fontSize, color: chartTheme.axis }} />
        <Bar dataKey="ok" name="OK" stackId="polls" fill={healthColours.ok} maxBarSize={MAX_BAR_PX} isAnimationActive={false} />
        <Bar dataKey="rate_limited" name="Rate limited" stackId="polls" fill={healthColours.rate_limited} maxBarSize={MAX_BAR_PX} isAnimationActive={false} />
        <Bar dataKey="error" name="Error" stackId="polls" fill={healthColours.error} maxBarSize={MAX_BAR_PX} isAnimationActive={false} />
      </BarChart>
      <p className="visually-hidden">
        Last hour: {totals.ok} successful polls, {totals.bad} failed.
      </p>
    </figure>
  )
}

export function AltitudeChart({ aircraft }: { aircraft: readonly LiveAircraft[] }) {
  const [ref, width] = useChartWidth()
  const data = useMemo(() => altitudeHistogram(aircraft), [aircraft])
  return (
    <figure className="chart live-chart" ref={ref}>
      <figcaption>Altitude distribution (1,000 m bands)</figcaption>
      <BarChart width={width} height={HEIGHT} data={data} margin={margin} barCategoryGap={1}>
        <CartesianGrid vertical={false} stroke={chartTheme.grid} />
        <XAxis {...axisProps} dataKey="label" interval="preserveStartEnd" />
        <YAxis {...axisProps} allowDecimals={false} width={44} />
        <Tooltip {...tooltipProps} />
        <Bar dataKey="count" name="Aircraft" fill={chartTheme.bar} radius={[3, 3, 0, 0]} isAnimationActive={false} />
      </BarChart>
      <p className="visually-hidden">
        {data[0].count} on the ground; {data.slice(1).reduce((n, b) => n + b.count, 0)} airborne with a known altitude.
      </p>
    </figure>
  )
}
