# M7: the Live page, explained

**What M7 adds:** the API pushes the live picture to browsers as it
changes, and the web app draws it: planes on the globe, a table, charts,
and an area picker. The poller (M5, M6) is unchanged, apart from collecting
the whole world by default.

**Read alongside:**
- [the spec](../specs/live-ui.md)
- [the report](../reports/M7-report.md)
- the code in `backend/internal/live/stream`, `backend/internal/httpapi/handlers_stream.go`,
  `web/src/live` and `web/src/components/live`

## The path of one poll
```
poller commit ─▶ pg_notify('positions') ─▶ hub LISTEN ─▶ one DB read ─▶ Picture
                                                                  │
         browser EventSource ◀── SSE frame ◀── per-client filter ◀┘
```
- **One read per poll, not one per client.** The hub rebuilds an immutable
  `Picture` once after each poll. Each client gets a filtered, cached
  encoding of that picture.
- **The poller signals at commit.** `pg_notify` is sent inside the write
  transaction, and PostgreSQL delivers it only when the transaction
  commits. So the hub never reads a half-written poll.
- **A timer backs up the signal.** The hub also refreshes every
  `LIVE_STREAM_REFRESH` (60 s), so a lost notification only delays things.

## Why Server-Sent Events, not WebSockets
- The data flows one way (server to browser), and SSE is plain HTTP: it
  passes through nginx, needs no extra library, and the browser's
  `EventSource` reconnects by itself.
- Each `snapshot` event is the **whole** picture for the client's filter,
  never a diff. A client that missed an event loses nothing: the next one
  is complete.

## Go idioms in M7

### Swapping a shared value without locks (`atomic.Pointer`)
```go
picture atomic.Pointer[Picture]   // hub.go
h.picture.Store(p)                // after a refresh
p := h.picture.Load()             // any handler, any goroutine
```
- The `Picture` is never changed after it's built, so readers need no lock.
  Swapping the pointer is a single indivisible step: a reader sees the old
  picture or the new one, never half of each.

### Back-pressure with a non-blocking send
```go
select {
case s.c <- res.pic: // the client's buffer (4 pictures) has room
default:             // full: this client is too slow
    drop(s)
}
```
- A plain `s.c <- pic` would block the hub on the slowest client, and then
  everyone would wait. `select` with `default` turns the send into "try,
  or give up". The dropped client's stream ends, and its `EventSource`
  reconnects to a fresh picture.
- **Stopping mid-write.** The dropped client's handler may be stuck in a
  write to a client that stopped reading. The hub also closes
  `sub.Gone()`, and a small goroutine in the handler waits on it and sets
  a write deadline in the past: the blocked `Write` fails at once.
  (Connection deadlines may be set from another goroutine; a mutex keeps
  the handler from setting a fresh one afterwards.)

### One goroutine owns the state (channels instead of a mutex)
- The hub's `run` loop is the only goroutine that touches the subscriber
  set. `Subscribe`, unsubscribe, notifications and refresh results all
  arrive as channel messages, so there is no shared map to lock.
- `notify` is a channel with a buffer of 1. Many notifications during a
  slow refresh collapse into "refresh once more afterwards".

### LISTEN on a dedicated connection
- A `LISTEN` belongs to one database session, so the hub keeps one
  connection outside the pool and blocks in `conn.WaitForNotification(ctx)`.
- Cancelling `ctx` ends the wait. If the connection dies, the hub reconnects
  with backoff and refreshes, and subscribers never notice. The e2e tests
  check this by killing the connection with `pg_terminate_backend`.

### Streaming through middleware (`http.ResponseController`)
```go
rc := http.NewResponseController(w)
_ = rc.SetWriteDeadline(time.Now().Add(writeTimeout))
_, err := w.Write(frame)
err = rc.Flush()
```
- Our middleware wraps the `ResponseWriter` (logging, metrics), and the
  wrapper doesn't have `Flush`. `ResponseController` follows `Unwrap()`
  down to the real connection.
- Without `Flush`, frames would sit in a buffer. The write deadline stops
  a client that has stopped reading from blocking its handler forever.

### Ending streams on shutdown (`RegisterOnShutdown`)
- `http.Server.Shutdown` waits for requests to finish, and a stream never
  finishes by itself. `apiServer.RegisterOnShutdown(api.Close)` closes the
  hub when shutdown starts, which ends every stream, so shutdown completes.

### A zero value that means "not set" (the area filter)
```go
type Area struct{ Lat, Lon, RadiusM float64 } // RadiusM 0: no area
type Filter struct { BBox live.BBox; Area Area; MaxAgeS int64 }
```
- The zero `Area` needs no extra `bool` flag, and `Filter` stays a
  comparable struct (numbers only), so it can be a map key: the hub caches
  one encoding per distinct filter.

## The area filter (collect everything, view a part)
- The poller collects the whole world (`LIVE_BBOX=-180,-90,180,90`, the
  6,000 simulated aircraft). Each visitor chooses a point and a radius, and
  the API filters by great-circle distance in Go.
- **This is how a real tracker works.** Ingestion is shared and as wide as
  the sources allow, and each client asks for the part it is looking at.
  A circle also works across the antimeridian and over the poles, which a
  box doesn't.
- With adsb.lol, coverage is still one 250 nm circle (its limit). Outside
  it, the picked area is simply empty.

## The web side
- **`useLiveStream(url)`** wraps `EventSource`. A new URL (a new area)
  closes the old stream and opens one with the filter.
  - The old picture stays drawn until the new stream's first snapshot,
    and the count says "Loading area…". That gives the "everything, then
    just the circle" reveal.
- **Planes on the globe** are one three.js `InstancedMesh`: one plane
  shape drawn N times in a single draw call, each copy with its own matrix
  and colour (by altitude band). The mesh is a child of the globe object,
  so it follows the globe's intro spin.
- **Smooth motion between polls:** each frame (at most 10 a second) moves
  every plane along its heading at its speed since the fix (the "direct"
  formula on a sphere, in `live/geo.ts`). It stops after twice the poll
  gap, at most 10 minutes, so stale planes don't fly off.
- **The browser clock isn't trusted.** The offset between the browser and
  the server's `as_of` is measured on each snapshot, so "40 s ago" and the
  motion are right even if the laptop clock is off.
- **Picking:** a click casts a ray from the camera; `InstancedMesh.raycast`
  says which plane was hit (planes behind the Earth are ignored). A click
  on the Earth itself sets the area centre (`toGlobeCoords`).
- **The area is in the URL** (`?lat=&lon=&r=`), so a link opens the same
  view and Back works.

## Try it
```sh
docker compose up -d --build
# http://localhost:3000/live: click the Earth, or pick an area and radius
curl -N "localhost:3000/api/v1/live/stream?lat=32&lon=34.9&radius_km=500"
curl "localhost:3000/api/v1/live/aircraft/<icao24>/track?since_s=3600"
```
