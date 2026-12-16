import { ApiError } from '../api/errors'

// Shared loading / error / empty states, so every page looks and behaves
// the same while waiting, failing or finding nothing.

export function Loading({ label = 'Loading…' }: { label?: string }) {
  return (
    <p className="state state-loading" role="status">
      {label}
    </p>
  )
}

/** Shows the problem+json `detail` when the API sent one. */
export function ErrorState({ error, title = 'Something went wrong' }: { error: unknown; title?: string }) {
  let message = 'Unexpected error.'
  if (error instanceof ApiError) {
    message = error.problem?.detail ?? error.message
    if (error.status === 404) title = 'Not found'
  } else if (error instanceof Error) {
    message = error.message === 'Failed to fetch' ? 'Could not reach the API.' : error.message
  }
  return (
    <div className="state state-error" role="alert">
      <strong>{title}</strong>
      <p>{message}</p>
    </div>
  )
}

export function Empty({ children }: { children: React.ReactNode }) {
  return <p className="state state-empty">{children}</p>
}
