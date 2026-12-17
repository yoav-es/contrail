import { createColumnHelper } from '@tanstack/react-table'
import { useId, useMemo, useState } from 'react'
import type { LiveAircraft } from '../../api/client'
import { formatAltitude, formatHeading, formatSpeed } from '../../live/format'
import { DataTable } from '../DataTable'
import { Empty } from '../States'
import type { AppFeatures } from '../tableFeatures'

// Sorting reads the accessor's value. Missing values (null) sort as -1 /
// "" so they gather at one end instead of breaking the comparison; the
// cells still show "–" for them.
const col = createColumnHelper<AppFeatures, LiveAircraft>()
const columns = col.columns([
  col.accessor((a) => a.callsign ?? '', {
    id: 'callsign',
    header: 'Callsign',
    cell: (info) => <span className="code">{info.row.original.callsign ?? '–'}</span>,
  }),
  col.accessor('icao24', { header: 'ICAO24', cell: (info) => <span className="code">{info.getValue()}</span> }),
  col.accessor((a) => a.altitude_m ?? -1, {
    id: 'altitude',
    header: 'Altitude',
    cell: (info) => formatAltitude(info.row.original.altitude_m),
  }),
  col.accessor((a) => a.velocity_ms ?? -1, {
    id: 'speed',
    header: 'Speed',
    cell: (info) => formatSpeed(info.row.original.velocity_ms),
  }),
  col.accessor((a) => a.heading_deg ?? -1, {
    id: 'heading',
    header: 'Heading',
    cell: (info) => formatHeading(info.row.original.heading_deg),
  }),
  col.accessor('on_ground', { header: 'On ground', cell: (info) => (info.getValue() ? 'Yes' : 'No') }),
  col.accessor('age_s', { header: 'Age', cell: (info) => `${info.getValue()} s` }),
])
const getRowId = (a: LiveAircraft) => a.icao24

interface Props {
  aircraft: readonly LiveAircraft[]
  selected: string | null
  onSelect: (icao24: string) => void
  pageSize?: number
}

/** The current snapshot as a table: sortable, searchable, 50 rows at a time. */
export function AircraftTable({ aircraft, selected, onSelect, pageSize = 50 }: Props) {
  const [text, setText] = useState('')
  const id = useId()
  const q = text.trim().toLowerCase()
  // Filtering 10,000 rows is cheap; useMemo keeps the array stable between
  // renders so DataTable doesn't recompute its rows for nothing.
  const rows = useMemo(
    () => (q ? aircraft.filter((a) => a.icao24.includes(q) || a.callsign?.toLowerCase().includes(q)) : [...aircraft]),
    [aircraft, q],
  )

  return (
    <>
      <form className="live-search" role="search" onSubmit={(e) => e.preventDefault()}>
        <label htmlFor={id}>Search aircraft</label>
        <input
          id={id}
          className="input"
          type="search"
          placeholder="Callsign or ICAO24"
          maxLength={20}
          value={text}
          onChange={(e) => setText(e.target.value)}
        />
      </form>
      {rows.length === 0 ? (
        <Empty>{aircraft.length === 0 ? 'No aircraft in the current picture.' : 'No aircraft match the search.'}</Empty>
      ) : (
        <DataTable
          data={rows}
          columns={columns}
          label="Aircraft"
          initialSort={[{ id: 'callsign', desc: false }]}
          pageSize={pageSize}
          getRowId={getRowId}
          onRowClick={(a) => onSelect(a.icao24)}
          selectedRowId={selected}
        />
      )}
    </>
  )
}
