import { useMemo } from 'react'
import { Bar, BarChart, CartesianGrid, ReferenceLine, Tooltip, XAxis, YAxis } from 'recharts'
import type { DistanceHistogram } from '../../api/client'
import { formatCount, formatKm } from '../../lib/format'
import { useElementSize } from '../../lib/useElementSize'
import { chartTheme, type TooltipProps } from './theme'

interface Bin {
  mid: number
  from_km: number
  to_km: number
  routes: number
}

const FALLBACK_WIDTH = 720
const HEIGHT = 300

/**
 * Route counts per distance band, with the median and 90th percentile as
 * dashed reference lines. The x axis is numeric (km), so the lines sit at
 * their exact distance, not at a band.
 */
export function DistanceHistogramChart({ data }: { data: DistanceHistogram }) {
  const [ref, size] = useElementSize<HTMLDivElement>()
  const width = size.width || FALLBACK_WIDTH
  const bins = useMemo<Bin[]>(() => data.items.map((b) => ({ ...b, mid: (b.from_km + b.to_km) / 2 })), [data.items])
  const end = data.items.at(-1)?.to_km ?? data.bucket_km
  const ticks = useMemo(() => {
    const step = Math.max(data.bucket_km, Math.ceil(end / 8 / 1000) * 1000) // about 8 labels
    const out: number[] = []
    for (let t = 0; t <= end; t += step) out.push(t)
    return out
  }, [data.bucket_km, end])
  const { median_km, p90_km } = data.summary

  return (
    <div ref={ref} className="chart">
      <p className="visually-hidden">
        Histogram of {formatCount(data.summary.routes)} routes in {formatKm(data.bucket_km)} bands, from 0 to {formatKm(end)}.
        {median_km !== null && ` Median ${formatKm(median_km)}.`}
        {p90_km !== null && ` 90% of routes are shorter than ${formatKm(p90_km)}.`}
      </p>
      <BarChart width={width} height={HEIGHT} data={bins} margin={{ top: 24, right: 16, bottom: 24, left: 8 }} barCategoryGap={1}>
        <CartesianGrid vertical={false} stroke={chartTheme.grid} />
        <XAxis
          type="number"
          dataKey="mid"
          domain={[0, end]}
          ticks={ticks}
          stroke={chartTheme.grid}
          tick={{ fill: chartTheme.axis, fontSize: chartTheme.fontSize }}
          tickFormatter={(v: number) => formatCount(v)}
          label={{ value: 'Distance (km)', position: 'insideBottom', offset: -14, fill: chartTheme.axis, fontSize: chartTheme.fontSize }}
        />
        <YAxis
          allowDecimals={false}
          width={48}
          stroke={chartTheme.grid}
          tick={{ fill: chartTheme.axis, fontSize: chartTheme.fontSize }}
          tickFormatter={(v: number) => formatCount(v)}
          label={{ value: 'Routes', angle: -90, position: 'insideLeft', fill: chartTheme.axis, fontSize: chartTheme.fontSize }}
        />
        <Tooltip cursor={{ fill: 'rgba(244, 184, 96, 0.08)' }} content={HistogramTooltip} />
        <Bar dataKey="routes" name="Routes" fill={chartTheme.bar} radius={[4, 4, 0, 0]} isAnimationActive={false} />
        {median_km !== null && <Reference x={median_km} name="median" />}
        {p90_km !== null && <Reference x={p90_km} name="p90" />}
      </BarChart>
      <details className="chart-data">
        <summary>Data table</summary>
        <table className="data-table">
          <thead>
            <tr>
              <th scope="col">Distance band</th>
              <th scope="col">Routes</th>
            </tr>
          </thead>
          <tbody>
            {data.items.map((b) => (
              <tr key={b.from_km}>
                <td>
                  {formatCount(b.from_km)}–{formatKm(b.to_km)}
                </td>
                <td>{formatCount(b.routes)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </details>
    </div>
  )
}

function Reference({ x, name }: { x: number; name: string }) {
  return (
    <ReferenceLine
      x={x}
      stroke={chartTheme.reference}
      strokeWidth={1.5}
      strokeDasharray="6 4"
      label={{ value: `${name} ${formatKm(x)}`, position: 'top', fill: chartTheme.label, fontSize: chartTheme.fontSize }}
    />
  )
}

function HistogramTooltip({ active, payload }: TooltipProps) {
  const bin = payload?.[0]?.payload as Bin | undefined
  if (!active || !bin) return null
  return (
    <div className="chart-tooltip">
      <strong>
        {formatCount(bin.from_km)}–{formatKm(bin.to_km)}
      </strong>
      <br />
      {formatCount(bin.routes)} {bin.routes === 1 ? 'route' : 'routes'}
    </div>
  )
}
