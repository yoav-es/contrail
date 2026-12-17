import { act, renderHook } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { installFakeEventSource, type FakeEventSource } from '../test/fakeEventSource'
import { aircraft, snapshot, status } from '../test/liveData'
import { REOPEN_DELAY_MS, useLiveStream } from './useLiveStream'

let ES: typeof FakeEventSource
beforeEach(() => {
  ES = installFakeEventSource()
})
afterEach(() => {
  vi.useRealTimers()
})

describe('useLiveStream', () => {
  it('opens one stream for the whole world and starts as connecting', () => {
    const { result } = renderHook(() => useLiveStream())
    expect(ES.instances).toHaveLength(1)
    expect(ES.latest().url).toBe('/api/v1/live/stream')
    expect(result.current).toMatchObject({ snapshot: null, status: null, connection: 'connecting', gapS: 60 })
  })

  it('keeps the latest status and snapshot', () => {
    const { result } = renderHook(() => useLiveStream())
    const es = ES.latest()
    es.open()
    es.emit('status', status({ state: 'delayed' }))
    es.emit('snapshot', snapshot([aircraft('f00001')]))
    expect(result.current.connection).toBe('open')
    expect(result.current.status?.state).toBe('delayed')
    expect(result.current.snapshot?.items.map((a) => a.icao24)).toEqual(['f00001'])

    es.emit('snapshot', snapshot([aircraft('f00002')], { poll_id: 2, as_of: '2026-12-17T12:01:00Z' }))
    expect(result.current.snapshot?.items.map((a) => a.icao24)).toEqual(['f00002'])
  })

  it('keeps the old snapshot after a URL change, marked not current until the new stream sends one', () => {
    const { result, rerender } = renderHook(({ url }) => useLiveStream(url), { initialProps: { url: '/api/v1/live/stream' } })
    expect(result.current.snapshotIsCurrent).toBe(false) // nothing yet
    ES.latest().emit('snapshot', snapshot([aircraft('f00001'), aircraft('f00002')]))
    expect(result.current.snapshotIsCurrent).toBe(true)

    rerender({ url: '/api/v1/live/stream?lat=50&lon=10&radius_km=500' })
    expect(ES.instances[0].closed).toBe(true)
    expect(result.current.snapshot?.items).toHaveLength(2) // still drawn
    expect(result.current.snapshotIsCurrent).toBe(false)

    ES.latest().emit('snapshot', snapshot([aircraft('f00001')], { poll_id: 2, as_of: '2026-12-17T12:01:00Z' }))
    expect(result.current.snapshot?.items).toHaveLength(1)
    expect(result.current.snapshotIsCurrent).toBe(true)
  })

  it('learns the median gap between snapshots and ignores repeats of the same poll', () => {
    const { result } = renderHook(() => useLiveStream())
    const es = ES.latest()
    const times = ['12:00:00', '12:03:00', '12:06:00', '12:06:00', '12:16:00']
    times.forEach((t, i) => es.emit('snapshot', snapshot([], { poll_id: i === 3 ? 3 : i + 1, as_of: `2026-12-17T${t}Z` })))
    // gaps: 180, 180, (repeat of poll 3 skipped), 600 → median 180
    expect(result.current.gapS).toBe(180)
  })

  it('measures the clock offset from the snapshot time', () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(Date.parse('2026-12-17T12:00:05Z')) // the browser is 5 s ahead
    const { result } = renderHook(() => useLiveStream())
    ES.latest().emit('snapshot', snapshot([]))
    expect(result.current.clockOffsetMs).toBe(5000)
  })

  it('ignores a malformed frame', () => {
    const { result } = renderHook(() => useLiveStream())
    ES.latest().emit('snapshot', '{not json')
    expect(result.current.snapshot).toBeNull()
  })

  it('shows reconnecting while the browser retries, and open again after', () => {
    const { result } = renderHook(() => useLiveStream())
    const es = ES.latest()
    es.open()
    es.fail()
    expect(result.current.connection).toBe('reconnecting')
    expect(ES.instances).toHaveLength(1) // the browser retries by itself
    es.open()
    expect(result.current.connection).toBe('open')
  })

  it('reopens the stream itself when the browser gives up (e.g. a 503)', () => {
    vi.useFakeTimers()
    const { result } = renderHook(() => useLiveStream())
    ES.latest().fail(true)
    expect(result.current.connection).toBe('reconnecting')
    expect(ES.latest().closed).toBe(true)
    act(() => vi.advanceTimersByTime(REOPEN_DELAY_MS))
    expect(ES.instances).toHaveLength(2)
    ES.latest().open()
    expect(result.current.connection).toBe('open')
  })

  it('closes the stream on unmount', () => {
    const { unmount } = renderHook(() => useLiveStream())
    const es = ES.latest()
    unmount()
    expect(es.closed).toBe(true)
  })
})
