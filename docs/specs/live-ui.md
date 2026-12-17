# Spec: live stream and live UI (M7)

**What M7 adds:** the live layer reaches the browser.
- The API pushes every poll to open browsers over **Server-Sent Events**.
- New read endpoints serve tracks and history.
- A **Live** page shows moving aircraft on the globe.

**The shapes** are in `api/openapi.yaml`:
- `/live/stream`, `/live/snapshot`, `/live/aircraft/{icao24}/track` and
  `/live/history`
- the schemas `LiveSnapshot`, `LiveTrack` and `LiveHistory`

This document fixes the behaviour.

```
poller: commit ─ pg_notify('positions', poll_id) ─▶ API hub (1 LISTEN conn)
                                                    │ reads aircraft once per poll
                                                    ▼
                                    in-memory snapshot (atomic.Pointer)
                                     │                 │
                        /live/snapshot (GET)     /live/stream (SSE) ─▶ N browsers
```

## 1. The hub (`backend/internal/live/stream`)
- **One goroutine owns the hub.** It holds one dedicated `pgx.Conn` (not
  from the pool) that runs `LISTEN positions` and waits with
  `WaitForNotification`.
- **On each notification** (the payload is the `poll_runs.id`), it reads the
  whole current picture **once**:
  - the `aircraft` rows with `last_seen` within 900 s, the largest
    `max_age_s` allowed
  - plus `/live/status`
- **Then it builds a `Picture`:** `poll_id`, `as_of`, `source`,
  `simulated`, the aircraft (as `LiveAircraft`, with `age_s` relative to
  `as_of`) and the status. It stores the `Picture` in an `atomic.Pointer`
  and broadcasts it to the subscribers.
- **A refresh timer** runs a refresh every 60 s even without a
  notification. It covers a missed `NOTIFY` and keeps `/live/status`
  ticking. A timer refresh sends the `status` event, and the `snapshot` event
  only if `poll_id` changed.
- **At startup** it builds the first `Picture` before serving, so a client
  that connects first still gets data. With no data yet, the picture is
  empty and `poll_id` is null.
- **If the `LISTEN` connection fails,** the hub reconnects with backoff (1 s
  doubling to 30 s). It refreshes right after reconnecting, because
  notifications sent while it was disconnected are lost. Each reconnect
  increments `contrail_live_stream_listen_reconnects_total`. While it's
  disconnected, the timer keeps the data at most 60 s old.
- **Order:** refreshes never overlap. If a notification arrives during a
  refresh, run one more refresh afterwards, not one per notification.
- **Limit:** the picture holds at most 10,000 aircraft, nearest `last_seen`
  first, with `truncated` set.

## 2. `/live/stream` (SSE)
- **Headers:** `Content-Type: text/event-stream`,
  `Cache-Control: no-store`, `X-Accel-Buffering: no` (for nginx),
  `Connection: keep-alive`. No ETag. The httpcache middleware doesn't apply.
- **Query:**
  - `bbox` and `max_age_s` are validated like `/live/aircraft`. A bad value
    gives a problem+json `400` before the stream starts.
  - **Each client's filter is applied in Go** to the shared picture. The
    database isn't queried per client.
- **The frame format** (UTF-8, `\n` line endings, a blank line ends an
  event):
  ```
  retry: 5000

  event: status
  data: {...LiveStatus...}

  id: 1234
  event: snapshot
  data: {...LiveSnapshot...}

  : ping
  ```
  - Each `data:` is one line of compact JSON.
  - **On connect:** `retry: 5000`, then `status`, then `snapshot` (from the
    current picture, filtered).
  - **After each new picture:** `status`, then `snapshot` if `poll_id`
    changed. After a timer refresh with the same `poll_id`: `status` only.
  - **Ping:** a `: ping` comment every 15 s.
  - **Flush** after every event, using `http.ResponseController`.
  - A `Last-Event-ID` request header is ignored: every connect gets a full
    snapshot anyway.
- **Back-pressure:**
  - Each subscriber has a buffered channel of 4 pictures.
  - **If a send would block,** the hub drops that subscriber: it closes its
    channel and the handler returns. It never blocks the broadcast loop.
    This increments `contrail_live_stream_dropped_total`. The browser
    reconnects and gets a fresh snapshot.
- **Clients:**
  - At most `LIVE_STREAM_MAX_CLIENTS` (default 200) at once. Beyond that the
    answer is problem+json `503`, with `Retry-After: 10`.
  - **When a client disconnects** (its request context is done), the handler
    unsubscribes and returns.
- **Shutdown:** when the API shuts down, the hub closes all subscriber
  channels and the handlers return, so `http.Server.Shutdown` isn't held up
  by open streams. Use `RegisterOnShutdown` or a base context.
- **Request metrics:**
  - `/live/stream` counts in `contrail_http_requests_total`.
  - **It's left out of the duration histogram,** because streams last
    minutes, which would ruin the latency quantiles.
  - Its own series: `contrail_live_stream_clients` (gauge),
    `contrail_live_stream_events_total{event="status|snapshot"}`,
    `contrail_live_stream_dropped_total`,
    `contrail_live_stream_refresh_total{trigger="notify|timer|reconnect|startup"}`
    and `contrail_live_stream_listen_reconnects_total`.

## 2a. The area filter (point and radius)
The poller collects as wide an area as its source allows (`LIVE_BBOX`,
the whole world by default with `replay`). Each client then picks the part
it wants to see, as a big flight tracker does: the collection is shared,
the view is per client.
- **Query** (on `/live/stream` and `/live/snapshot`):
  - `lat` (−90..90) and `lon` (−180..180), in degrees: the centre. Both or
    neither.
  - `radius_km` (integer, 50..5000, default 1000): only valid with `lat`
    and `lon`.
  - Separate parameters, not a pair: `bbox` is lon-first and people write
    lat-first, so named parameters can't be swapped by mistake.
- **Matching:** an aircraft is in the area when its great-circle distance
  from the centre (spherical earth, `live.Distance`) is at most the radius.
  The circle works across the antimeridian and over the poles, unlike a box.
- **Errors (`400`, problem+json, before a stream starts):** only one of
  `lat` and `lon`; `radius_km` without them; any out-of-range or
  non-numeric value; `bbox` together with `lat`/`lon` (choose one).
- **Applied in Go** to the shared picture, like `bbox`; encodings are cached
  per filter as before.

## 3. `/live/snapshot`
The current picture, filtered by `bbox` or the area, and `max_age_s`, like the stream,
as a single `LiveSnapshot`. It's read from the hub's `atomic.Pointer`, with
no database access. It sends `no-store`.

## 4. `/live/aircraft/{icao24}/track`
- **Address:** `icao24` matches `^[0-9a-fA-F]{6}$` and is lowercased.
  Anything else is a `400`.
- **Source:** the source of the aircraft's latest row in `aircraft`. With
  no row there, the source of its latest `positions` row inside the window.
- **Points:** `positions` rows for (source, icao24) with
  `observed_at >= now − since_s`, oldest first.
  - **Thinning:** if there are more than 5,000, keep every k-th row
    (k = ceil(n / 5000)), **always keep the last one**, and set `truncated`.
  - `callsign` comes from the latest `aircraft` row, null if there is none.
- **No points** in the window gives `404`.
- **Performance:** it uses the `positions` primary key (source, icao24,
  observed_at), within the partitions of the window. The target is under
  20 ms for a 2 h track.

## 5. `/live/history`
- **Rows:** `poll_runs` with `finished_at >= now − window_s`, oldest
  first.
- **Mapping:** `at` = `finished_at`; `aircraft` = `aircraft_count`.
- **Limit:** at most 2,000 items, the newest kept when there are more.

## 6. Configuration
| Variable | Default | Meaning |
|---|---|---|
| `LIVE_STREAM_MAX_CLIENTS` | `200` | Concurrent SSE streams, 1–10,000 |
| `LIVE_STREAM_REFRESH` | `60s` | The hub's safety refresh, at least 5 s |

These are read by `cmd/api` and passed through in Compose.

## 7. The Live page (`web/`)
- **Where:** a new route, `/live`, linked as "Live" in the navigation.
- **The data hook:**
  - `useLiveStream()` opens one `EventSource('/api/v1/live/stream')` for the
    whole world, with no bbox.
  - **It keeps:** the latest snapshot; the latest status; and the
    connection state (`connecting`, `open` or `reconnecting`).
  - It closes the stream on unmount.
- **The globe (`LiveGlobe`)** reuses the existing globe setup (texture,
  WebGL check, sizing):
  - **Aircraft are plane silhouettes,** a flat outline of a few triangles.
    They're drawn as **one `THREE.InstancedMesh`**, so thousands of aircraft
    are one draw call. They lie tangent to the sphere, rotated to
    `heading_deg` (clockwise from north). A null heading means north.
  - **Colour by altitude:**

    | Altitude | Colour |
    |---|---|
    | On the ground | grey |
    | Under 3,000 m | green |
    | 3,000–8,000 m | amber |
    | Over 8,000 m | blue |
    | Unknown | white |

  - **Size:** constant on the globe, chosen to be readable at the default
    zoom.
  - **Clicking** a plane selects it. The pick is a raycast on the instanced
    mesh, which returns the instance id. The selected plane is highlighted.
- **Extrapolation** (smooth motion between polls):
  - Between snapshots, each airborne aircraft with a known velocity and
    heading is moved along the great circle from its last fix:
    distance = `velocity_ms × elapsed`.
  - `elapsed` = now − `last_seen`, **capped at
    min(2 × the observed gap between snapshots, 600 s)**. The gap is the
    median of the last gaps, 60 s until known.
  - Aircraft on the ground, or with a null velocity or heading, don't move.
  - **The update rate** is at most 10 per second (`requestAnimationFrame`,
    throttled). It rewrites the instance matrices only.
  - **On a new snapshot,** every aircraft snaps to its reported position.
  - **The maths:** the destination point on a sphere (the "direct" formula)
    goes in a pure function with unit tests.
- **The info panel**, when an aircraft is selected:
  - **Fields:** callsign (or icao24), icao24, source, altitude, speed (also
    in knots), heading, vertical rate, on ground, last seen ("40 s ago").
    The values update with each snapshot.
  - **Track:** fetch `/live/aircraft/{icao24}/track?since_s=7200` and draw
    it as a path on the globe. Refetch it when a new snapshot arrives while
    the aircraft is still selected.
  - It closes with a button or Escape.
  - **If the aircraft disappears** from the snapshot, the panel shows "no
    longer reported" and keeps the last values.
- **The status badge:**
  - The `status.state` as a coloured label: live, delayed, down or no data.
  - The source, and a **"Simulated"** tag when `simulated` is true.
  - "Updated N s ago", ticking locally from `last_success_at`.
  - "Reconnecting…" while the stream is down.
- **The aircraft table:**
  - **Rows:** the current snapshot's aircraft.
  - **Columns:** callsign, icao24, altitude, speed, heading, on ground, age.
  - **Features:** sortable, searchable by callsign or icao24, paginated
    50 per page with the existing `DataTable`.
  - **Clicking a row** selects that aircraft on the globe.
- **Charts (Recharts, the existing theme):**
  1. **Aircraft over the last hour:** a line of `/live/history` items with
     status `ok` (`at`, `aircraft`).
  2. **Poll health:** stacked bars of polls per 5-minute bucket by status
     (ok, rate_limited, error), over the last hour.
  3. **Altitude distribution:** a histogram of the current snapshot in
     1,000 m buckets, with "on ground" as its own bar.

  `/live/history` is refetched on each new snapshot.
- **The attribution line** under the globe:
  - with `source` `adsblol`: "Live data: adsb.lol (ODbL)"
  - with `replay`: "Simulated traffic"
  - with `recorded`: "Recorded data"
  - with `opensky`: the OpenSky citation from live-sources.md §11
- **The area selector** (§2a):
  - **Click the Earth** (not a plane) to centre the area there; a ring on
    the globe shows it. A click on a plane still selects the plane.
  - **Radius:** 250, 500, 1,000 (default) or 2,000 km.
  - **Presets:** World (no filter), Europe, Middle East, North America,
    East Asia, Israel. A preset turns the globe to its centre.
  - **The URL** holds the area (`?lat=&lon=&r=`), so it can be shared and
    Back works. World is the plain `/live`.
  - **What follows the area:** the stream (reopened with the new query),
    so the globe, table, count and altitude chart. The hour and poll-health
    charts come from poll totals and stay global, labelled "all areas".
  - **Switching areas:** the previous picture stays drawn until the new
    stream's first snapshot replaces it (no empty flash); meanwhile the
    count reads "Loading area…".
- **Without WebGL:** the existing fallback message. The table, badge and
  charts still work.
- **Mock mode** (`npm run dev:mock`): the MSW mocks serve
  `/live/history`, `/live/snapshot` and the track. They also serve a mock
  stream that sends a moving fake fleet (made-up data, a few dozen
  aircraft) every 5 s, so the page can be developed without the backend.
- **Tests (Vitest):**
  - the extrapolation maths
  - the hook's event handling (with a fake `EventSource`)
  - the badge states
  - the panel, including "no longer reported"
  - the table's row selection
  - the chart data mapping

  The globe itself is mocked in tests, as today.

## 8. Tests (backend; the tester writes them from this spec only)
- **Stream:**
  - The connect sequence is `retry`, `status`, then `snapshot`.
  - A new poll pushes a `status` and a `snapshot` to every client.
  - The bbox and `max_age_s` filters apply.
  - A ping arrives within about 15 s.
  - A `400` for a bad bbox.
  - **The area filter (§2a):** only aircraft within `radius_km` of
    (`lat`, `lon`) arrive, on the stream and the snapshot alike; a circle
    across the antimeridian works; each `400` case of §2a.
  - A `503` beyond the client limit.
  - A client that doesn't read is dropped, and a fresh connect works.
  - A disconnect lowers the clients gauge.
  - Shutdown ends the streams quickly.
  - After the `LISTEN` connection is killed (`pg_terminate_backend`), the
    hub reconnects and updates continue.
- **Snapshot:** it equals the stream's latest snapshot for the same
  filters.
- **Track:**
  - oldest first
  - the window applies
  - thinning above 5,000 points keeps the last one
  - `400` and `404`
  - with two sources, the latest row's source is used
- **History:** the window, the order, and the mapping.
- **Stress:** 300 concurrent stream clients all receive each new snapshot
  within 2 s, and the hub reads the database once per poll. That's checked
  with the refresh counter or a query count.

## 9. Release (after M7 integration)
v0.2.0 follows CONTRIBUTING.md:
- the CHANGELOG section
- the versions in `openapi.yaml` and `web/package.json`
- the tag, the images and the GitHub Release

It happens **only with the owner's OK.**
