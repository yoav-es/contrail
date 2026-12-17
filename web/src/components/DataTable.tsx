import { useState } from 'react'
import { useTable, type ColumnDef, type RowData, type SortingState } from '@tanstack/react-table'
import { tableFeatureSet, type AppFeatures } from './tableFeatures'

// A generic table on top of TanStack Table (which is "headless": it sorts
// and models rows, we render the HTML). `T` is the row type, so columns are
// type-checked against the data, much like a generic function in Go.
// Pass `columns` and `data` that are stable between renders (module-level
// constants or useMemo): TanStack recomputes its row models when they change.

export type Column<T extends RowData> = ColumnDef<AppFeatures, T, any>

interface Props<T extends RowData> {
  data: T[]
  columns: Column<T>[]
  /** Accessible name for the table. */
  label: string
  initialSort?: SortingState
  /** Turn off client sorting, e.g. for server-ordered, paginated lists. */
  sortable?: boolean
  /** Render only the first N rows, with a "Show more" button. */
  pageSize?: number
  getRowId?: (row: T) => string
  /** Makes rows clickable (and focusable: Enter or Space selects). */
  onRowClick?: (row: T) => void
  /** The row id to mark as selected (needs `getRowId`). */
  selectedRowId?: string | null
}

export function DataTable<T extends RowData>({
  data,
  columns,
  label,
  initialSort = [],
  sortable = true,
  pageSize,
  getRowId,
  onRowClick,
  selectedRowId,
}: Props<T>) {
  const [visible, setVisible] = useState(pageSize ?? Infinity)
  const table = useTable({
    features: tableFeatureSet,
    columns,
    data,
    getRowId,
    enableSorting: sortable,
    initialState: { sorting: initialSort },
  })

  const rows = table.getRowModel().rows
  const shown = rows.slice(0, visible)

  return (
    <div className="table-wrap">
      <table className="data-table" aria-label={label}>
        <thead>
          {table.getHeaderGroups().map((group) => (
            <tr key={group.id}>
              {group.headers.map((header) => {
                const sorted = header.column.getIsSorted()
                const canSort = header.column.getCanSort()
                return (
                  <th
                    key={header.id}
                    scope="col"
                    aria-sort={sorted === 'asc' ? 'ascending' : sorted === 'desc' ? 'descending' : undefined}
                  >
                    {header.isPlaceholder ? null : canSort ? (
                      <button type="button" className="sort-button" onClick={header.column.getToggleSortingHandler()}>
                        <table.FlexRender header={header} />
                        <span aria-hidden="true" className="sort-mark">
                          {sorted === 'asc' ? '▲' : sorted === 'desc' ? '▼' : '↕'}
                        </span>
                      </button>
                    ) : (
                      <table.FlexRender header={header} />
                    )}
                  </th>
                )
              })}
            </tr>
          ))}
        </thead>
        <tbody>
          {shown.map((row) => (
            <tr
              key={row.id}
              {...(onRowClick && {
                className: 'clickable-row',
                tabIndex: 0,
                'aria-selected': row.id === selectedRowId,
                onClick: () => onRowClick(row.original),
                onKeyDown: (e: React.KeyboardEvent) => {
                  if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault()
                    onRowClick(row.original)
                  }
                },
              })}
            >
              {row.getAllCells().map((cell) => (
                <td key={cell.id}>
                  <table.FlexRender cell={cell} />
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
      {rows.length > shown.length && (
        <button type="button" className="button" onClick={() => setVisible((v) => v + (pageSize ?? rows.length))}>
          Show more ({rows.length - shown.length} hidden)
        </button>
      )}
    </div>
  )
}
