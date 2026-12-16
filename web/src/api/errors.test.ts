import { describe, expect, it } from 'vitest'
import { ApiError, shouldRetry, unwrap } from './errors'

const response = (status: number) => new Response(null, { status })

describe('unwrap', () => {
  it('returns data on success', () => {
    expect(unwrap({ data: { ok: 1 }, response: response(200) })).toEqual({ ok: 1 })
  })

  it('throws an ApiError carrying the problem detail', () => {
    const problem = { type: 'about:blank', title: 'Not Found', status: 404, detail: 'airport "XYZ" not found' }
    const run = () => unwrap({ error: problem, response: response(404) })
    expect(run).toThrow(ApiError)
    expect(run).toThrow('airport "XYZ" not found')
  })

  it('copes with a non-JSON error body (e.g. a proxy error page)', () => {
    try {
      unwrap({ error: '<html>Bad Gateway</html>', response: response(502) })
      expect.unreachable()
    } catch (err) {
      expect(err).toBeInstanceOf(ApiError)
      expect((err as ApiError).problem).toBeNull()
      expect((err as ApiError).message).toBe('Request failed with status 502')
    }
  })
})

describe('shouldRetry', () => {
  it('does not retry client errors', () => {
    expect(shouldRetry(0, new ApiError(404, null))).toBe(false)
  })
  it('retries server and network errors twice', () => {
    expect(shouldRetry(0, new ApiError(503, null))).toBe(true)
    expect(shouldRetry(1, new TypeError('Failed to fetch'))).toBe(true)
    expect(shouldRetry(2, new TypeError('Failed to fetch'))).toBe(false)
  })
})
