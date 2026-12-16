import { useId, useState } from 'react'
import type { AirportSummary } from '../api/client'
import { useAirportSearch } from '../api/hooks'
import { airportCode, airportPlace } from '../lib/format'
import { useDebouncedValue } from '../lib/useDebouncedValue'
import { ErrorState } from './States'

interface Props {
  onSelect: (airport: AirportSummary) => void
  /** Accessible name of the input; give each search on a page its own. */
  label?: string
  /** Show the label above the input instead of hiding it. */
  showLabel?: boolean
}

/** Search box for airports: type a code, name or city, pick a result. */
export function AirportSearch({ onSelect, label = 'Search airports', showLabel = false }: Props) {
  const [text, setText] = useState('')
  const q = useDebouncedValue(text, 250) // don't send a request per keystroke
  const search = useAirportSearch(q)
  const inputId = useId()
  const listId = useId()
  const showResults = text.trim() !== '' && q.trim() !== ''

  return (
    <div className="search">
      <label htmlFor={inputId} className={showLabel ? 'search-label' : 'visually-hidden'}>
        {label}
      </label>
      <input
        id={inputId}
        type="search"
        className="input"
        placeholder="Airport, city or code (e.g. TLV)"
        autoComplete="off"
        value={text}
        maxLength={100}
        aria-controls={listId}
        onChange={(e) => setText(e.target.value)}
      />
      {showResults && (
        <div id={listId} className="search-results">
          {search.isPending ? (
            <p className="state state-loading" role="status">
              Searching…
            </p>
          ) : search.isError ? (
            <ErrorState error={search.error} title="Search failed" />
          ) : search.data.items.length === 0 ? (
            <p className="state state-empty">No airports match “{q.trim()}”.</p>
          ) : (
            <ul aria-label="Matching airports">
              {search.data.items.map((a) => (
                <li key={a.ident}>
                  <button
                    type="button"
                    onClick={() => {
                      onSelect(a)
                      setText('')
                    }}
                  >
                    <span className="code">{airportCode(a)}</span>
                    <span className="search-name">{a.name}</span>
                    <span className="muted">{airportPlace(a)}</span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </div>
  )
}
