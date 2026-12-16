import { createColumnHelper } from '@tanstack/react-table'
import { useId, useMemo, useState } from 'react'
import { Link } from 'react-router'
import type { AirlineSummary } from '../api/client'
import { useAirlines, useCountries, type AirlineFilters } from '../api/hooks'
import { DataTable } from '../components/DataTable'
import type { AppFeatures } from '../components/tableFeatures'
import { Empty, ErrorState, Loading } from '../components/States'
import { useDebouncedValue } from '../lib/useDebouncedValue'

const col = createColumnHelper<AppFeatures, AirlineSummary>()
const columns = col.columns([
  col.accessor('name', {
    header: 'Airline',
    cell: (info) => <Link to={`/airlines/${info.row.original.id}`}>{info.getValue()}</Link>,
  }),
  col.accessor('iata', { header: 'IATA', cell: (info) => <span className="code">{info.getValue() ?? '–'}</span> }),
  col.accessor('icao', { header: 'ICAO', cell: (info) => <span className="code">{info.getValue() ?? '–'}</span> }),
  col.accessor('country_code', { header: 'Country', cell: (info) => info.getValue() ?? '–' }),
  col.accessor('active', {
    header: 'Status',
    cell: (info) => (info.getValue() ? 'Active' : <span className="muted">Inactive</span>),
  }),
])
const getRowId = (a: AirlineSummary) => String(a.id)

type ActiveFilter = 'all' | 'active' | 'inactive'

/** Airlines (`/airlines`): search and filters over a cursor-paginated list. */
export function AirlinesPage({ pageSize = 50 }: { pageSize?: number }) {
  const [text, setText] = useState('')
  const [country, setCountry] = useState('')
  const [active, setActive] = useState<ActiveFilter>('all')
  const q = useDebouncedValue(text.trim(), 300)
  const countries = useCountries()
  const ids = { q: useId(), country: useId(), active: useId() }

  // Empty filters are left out: the API rejects `q=` (minLength 1).
  const filters: AirlineFilters = {
    q: q || undefined,
    country: country || undefined,
    active: active === 'all' ? undefined : active === 'active',
  }
  const airlines = useAirlines(filters, pageSize)
  // All pages loaded so far, as one list. Memoized so the table gets a
  // stable array between renders.
  const rows = useMemo(() => airlines.data?.pages.flatMap((p) => p.items) ?? [], [airlines.data])

  return (
    <div className="page">
      <header className="page-header">
        <h1>Airlines</h1>
        <p className="muted">Ordered by number of routes. Search by name or code.</p>
      </header>

      <form className="filters" role="search" onSubmit={(e) => e.preventDefault()}>
        <div className="field">
          <label htmlFor={ids.q}>Search</label>
          <input
            id={ids.q}
            className="input"
            type="search"
            placeholder="Name, IATA or ICAO"
            maxLength={100}
            value={text}
            onChange={(e) => setText(e.target.value)}
          />
        </div>
        <div className="field">
          <label htmlFor={ids.country}>Country</label>
          <select id={ids.country} className="input" value={country} onChange={(e) => setCountry(e.target.value)}>
            <option value="">All countries</option>
            {countries.data?.items.map((c) => (
              <option key={c.code} value={c.code}>
                {c.name}
              </option>
            ))}
          </select>
        </div>
        <div className="field">
          <label htmlFor={ids.active}>Status</label>
          <select
            id={ids.active}
            className="input"
            value={active}
            onChange={(e) => setActive(e.target.value as ActiveFilter)}
          >
            <option value="all">All</option>
            <option value="active">Active</option>
            <option value="inactive">Inactive</option>
          </select>
        </div>
      </form>

      {airlines.isPending ? (
        <Loading label="Loading airlines…" />
      ) : airlines.isError && rows.length === 0 ? (
        <ErrorState error={airlines.error} />
      ) : rows.length === 0 ? (
        <Empty>No airlines match these filters.</Empty>
      ) : (
        <>
          <DataTable label="Airlines" data={rows} columns={columns} sortable={false} getRowId={getRowId} />
          {airlines.isFetchNextPageError && <ErrorState error={airlines.error} title="Could not load more" />}
          <p className="table-footer">
            <span className="muted">{rows.length} shown</span>
            {airlines.hasNextPage && (
              <button
                type="button"
                className="button"
                disabled={airlines.isFetchingNextPage}
                onClick={() => airlines.fetchNextPage()}
              >
                {airlines.isFetchingNextPage ? 'Loading…' : 'Load more'}
              </button>
            )}
          </p>
        </>
      )}
    </div>
  )
}
