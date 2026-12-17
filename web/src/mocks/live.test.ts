import { describe, expect, it } from 'vitest'
import type { LiveSnapshot, LiveStatus } from '../api/client'
import { distanceM } from '../live/geo'
import { parseSse } from './eventSource'
import { handle } from './handlers'
import { fleet, mockSnapshot, mockTrack } from './live'

const get = (path: string) => handle('GET', new URL(`http://localhost/api/v1${path}`))

describe('parseSse', () => {
  it('splits frames, skips retry and comments, keeps the unfinished rest', () => {
    const { frames, rest } = parseSse('retry: 5000\n\nevent: status\ndata: {"a":1}\n\n: ping\n\nid: 7\nevent: snapshot\ndata: {"b"')
    expect(frames).toEqual([{ event: 'status', data: '{"a":1}', id: undefined }])
    expect(rest).toBe('id: 7\nevent: snapshot\ndata: {"b"')
    expect(parseSse(rest + ':2}\n\n').frames).toEqual([{ event: 'snapshot', data: '{"b":2}', id: '7' }])
  })
})

describe('mock live API', () => {
  it('streams retry, status and snapshot on connect, as text/event-stream', async () => {
    const response = get('/live/stream')
    expect(response.headers.get('Content-Type')).toBe('text/event-stream')
    const reader = response.body!.pipeThrough(new TextDecoderStream()).getReader()
    let text = ''
    while (parseSse(text).frames.length < 2) text += (await reader.read()).value
    await reader.cancel() // stops the 5 s timer
    expect(text.startsWith('retry: 5000\n\n')).toBe(true)
    const { frames } = parseSse(text)
    expect(frames.map((f) => f.event)).toEqual(['status', 'snapshot'])
    const status = JSON.parse(frames[0].data) as LiveStatus
    const snapshot = JSON.parse(frames[1].data) as LiveSnapshot
    expect(status).toMatchObject({ state: 'live', source: 'replay', simulated: true })
    expect(snapshot.items).toHaveLength(fleet.length)
    expect(frames[1].id).toBe(String(snapshot.poll_id))
  })

  it('moves the fleet between polls, except parked aircraft', () => {
    const t = Date.parse('2026-12-17T12:00:00Z')
    const a = mockSnapshot(t)
    const b = mockSnapshot(t + 5000)
    expect(b.poll_id).toBe(a.poll_id! + 1)
    a.items.forEach((x, i) => {
      const moved = distanceM(x.location, b.items[i].location)
      if (x.on_ground) expect(moved).toBe(0)
      else expect(moved).toBeGreaterThan(x.velocity_ms! * 4)
    })
    expect(a.items.every((x) => /^f0[0-9a-f]{4}$/.test(x.icao24))).toBe(true)
  })

  it('serves a track oldest first that ends at the latest fix', () => {
    const now = Date.parse('2026-12-17T12:00:00Z')
    const plane = mockSnapshot(now).items[1]
    const track = mockTrack(plane.icao24, 7200, now)!
    const times = track.points.map((p) => Date.parse(p.at))
    expect(times).toEqual([...times].sort((x, y) => x - y))
    expect(track.points.at(-1)!.location).toEqual(plane.location)
  })

  it('answers 400 and 404 for the track like the API', async () => {
    expect(get('/live/aircraft/xyz/track').status).toBe(400)
    expect(get('/live/aircraft/abcdef/track').status).toBe(404)
    expect(get(`/live/aircraft/${fleet[0].icao24.toUpperCase()}/track?since_s=600`).status).toBe(200)
    expect(get('/live/history?window_s=10').status).toBe(400)
    const history = await get('/live/history').json()
    expect(history.items).toHaveLength(60)
  })

  it('filters the snapshot by area like the API', async () => {
    const all: LiveSnapshot = await get('/live/snapshot').json()
    const centre = all.items[0].location
    const near: LiveSnapshot = await get(`/live/snapshot?lat=${centre.lat}&lon=${centre.lon}&radius_km=300`).json()
    expect(near.items.length).toBeGreaterThan(0)
    expect(near.items.length).toBeLessThan(all.items.length)
    for (const a of near.items) expect(distanceM(centre, a.location)).toBeLessThanOrEqual(300_000)
    for (const bad of ['?lat=1', '?radius_km=500', '?lat=0&lon=0&radius_km=49', '?bbox=0,0,1,1&lat=0&lon=0']) {
      expect(get(`/live/snapshot${bad}`).status).toBe(400)
      expect(get(`/live/stream${bad}`).status).toBe(400)
    }
  })
})
