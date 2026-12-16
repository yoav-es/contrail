import type { Problem } from './client'

// ApiError carries the HTTP status and, when the server sent one, the
// RFC 9457 problem body. Hooks throw it; React Query stores it in `error`;
// <ErrorState> shows its `detail`.
export class ApiError extends Error {
  readonly status: number
  readonly problem: Problem | null

  constructor(status: number, body: unknown) {
    const problem = isProblem(body) ? body : null
    super(problem?.detail ?? problem?.title ?? `Request failed with status ${status}`)
    this.name = 'ApiError'
    this.status = status
    this.problem = problem
  }
}

function isProblem(body: unknown): body is Problem {
  return (
    typeof body === 'object' &&
    body !== null &&
    'title' in body &&
    'status' in body &&
    typeof (body as Problem).title === 'string'
  )
}

// unwrap turns openapi-fetch's `{ data, error, response }` result into
// "return the data or throw", which is what React Query expects.
// It is the TypeScript version of Go's `if err != nil { return err }`.
export function unwrap<T>(result: { data?: T; error?: unknown; response: Response }): T {
  if (result.error !== undefined || result.data === undefined) {
    throw new ApiError(result.response.status, result.error)
  }
  return result.data
}

// Client errors (4xx) won't fix themselves, so don't retry them.
export function shouldRetry(failureCount: number, error: unknown): boolean {
  if (error instanceof ApiError && error.status >= 400 && error.status < 500) {
    return false
  }
  return failureCount < 2
}
