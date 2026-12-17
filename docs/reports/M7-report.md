# M7 report: the Live page

**Built by:**
- **Backend builder agent:** the stream hub, `/live/stream`, `/live/snapshot`,
  the track and history endpoints, and metrics.
- **Frontend builder agent:** the Live page (globe, panel, table, charts,
  badge), the stream hook and the mocks.
- **Tester agents:** black-box e2e tests written from the spec only, one
  for the stream and endpoints, and one later for the area filter.
- **Lead:** the contract and spec, Compose, the dashboard, integration,
  the area filter, the fixes found in the browser, and the docs.

**Module doc:** [M7-live-ui.md](../modules/M7-live-ui.md)

## What was done
- **The stream hub** (`internal/live/stream`):
  - one refresh per poll, triggered by `pg_notify` at commit, with a 60 s
    timer as a fallback
  - an immutable `Picture` behind an `atomic.Pointer`
  - encodings cached for each filter
  - buffered client channels (4 pictures); slow clients are dropped
  - a dedicated `LISTEN` connection that reconnects with backoff
- **Endpoints:**
  - `/live/stream`: SSE frames `retry`, `status` and `snapshot`, a ping
    every 15 s, at most 200 clients (a 503 with `Retry-After` beyond that)
  - `/live/snapshot`: the same picture, once
  - `/live/aircraft/{icao24}/track`: thinned to 5,000 points, always
    keeping the last one
  - `/live/history`: per-poll counts
- **The area filter** (added during the milestone, see "Changes from the
  plan"):
  - `lat`, `lon` and `radius_km` on the stream and the snapshot
  - great-circle matching in Go
  - a 400 for each invalid combination
  - the poller's default `LIVE_BBOX` is now the whole world
- **The Live page:**
  - planes in one `InstancedMesh`, coloured by altitude and extrapolated
    between polls
  - picking, an info panel with the track
  - the status badge, a sortable and searchable table
  - three charts (aircraft over the last hour, poll health, altitude
    distribution) and the attribution line
  - the area picker: click the Earth, or choose a preset and a radius; the
    area is kept in the URL
- **Ops:** `LIVE_STREAM_MAX_CLIENTS` and `LIVE_STREAM_REFRESH` in Compose,
  and 4 new Grafana panels (stream clients, events/s, hub refreshes, drops
  and reconnects).

## Verified
| Check | Result |
|---|---|
| `go test ./...` | All packages pass, including the stream e2e tests (connect order, filters, ping, 400 and 503, a slow client dropped, shutdown, `LISTEN` killed and recovered, 300 concurrent clients, track and history) and 15 area-filter e2e cases (exact radii, the default radius, the antimeridian, the north pole, stream vs snapshot, 29 bad queries) |
| The testers' tests vs the builders' code | Passed after one harness fix (see below). The area tester found no bugs. |
| gofmt, vet, golangci-lint, `sqlc diff`, Redocly lint, generated types | Clean |
| Web: oxlint, `tsc -b`, vitest, build | Clean; **153 tests**, passing in repeated full runs |
| The running stack (through the web container's nginx) | SSE frames arrive at once (no proxy buffering). 6,000 aircraft worldwide; 183 within 1,000 km of central North America, 30 within 500 km of Tokyo; a bad query gives 400 |
| In the browser (owner) | The owner used the page: the plane panel with its track, and switching areas. They found the intro-spin bug (fixed). |

## Problems and solutions
| Problem | Solution |
|---|---|
| **The planes stood still while the globe spun** when the page opened (found by the owner) | The globe's intro animation spins its own object, and the planes were added to the scene root. The mesh is now a child of the globe object. |
| **Only Europe and the Middle East were visible,** and changing that meant editing `.env` ("scaffolding lying around", the owner said) | The owner's idea: pick a point and see everything around it. Built as "collect the world, filter per client" (see "Changes from the plan"). |
| **The stress test failed on Windows:** 300 simultaneous dials, with "connection refused" | Windows caps the accept backlog near 200. The test checks 300 *connected* clients, so it now dials 50 at a time. On Linux (CI) nothing changes. |
| **CI (Linux) failed `TestLiveStreamSlowReader`:** the dropped client's response "did not end within 20 s". It passed on Windows. | Reproduced in a Linux container and diagnosed with a goroutine dump (SIGQUIT) and the socket's send queue. The kernel still held ~2.4 MB for the client, and the test's own 4 KB receive buffer drained it at ~40 KB/s, so the test timed the kernel, not the handler. The test now keeps the default receive buffer. **Also fixed in the code:** a dropped client's write is cut at once (the hub closes a new `Gone()` channel, and the handler sets a past write deadline), instead of waiting up to the 20 s write deadline. This also speeds up shutdown. A new handler test fails on the old code (30 s) and passes on the new one (0.5 s). |
| **Two web nav tests failed** when the backend suite ran at the same time | Each is the first test in its file, so it pays for the cold import of the lazy page chunk. Their lookups wait up to 10 s, with a comment saying why. |
| One full web run failed in every file before any test ran | It didn't happen again, and its output wasn't kept. It looks like the runner failed to start, not the code. Not explained. |
| On an area change the count briefly claimed the world's total "in this area" | The hook records which URL each snapshot came from. Until the new stream sends one, the count says "Loading area…" and the old picture stays drawn. |
| Several builder notes: the hub isn't started under `app.NewHandler`, a 20 s write deadline could delay shutdown, a 15 s ping | Checked in integration. The harness starts the hub, and shutdown closes streams through `RegisterOnShutdown`. The write deadline no longer delays shutdown (see the CI row above). |

## Changes from the plan
- **The area filter and the world default are new in M7.** The plan had a
  fixed area set by `LIVE_BBOX`. Now the collection is shared and as wide
  as the source allows, and each visitor views a part.
  - **Cost:** about 1.7 GB a day instead of 0.6 GB (3.5–5.2 GB on disk at
    48 h retention). The ingestion spec explains how to lower it.
- The hour and poll-health charts stay global (they come from poll totals)
  and are labelled "all areas". Per-area history would need a query over
  `positions`, which can come later.

## Agents and cost
| Agent | Tokens |
|---|---|
| Backend builder | ~209k |
| Frontend builder | ~179k |
| Tester (stream and endpoints) | ~170k |
| Tester (area filter) | ~102k |
| **Total** | **~660k** (the estimate was 500–600k; the area filter was added later) |

## Open items
1. **Release v0.2.0**, with the owner's OK: the CHANGELOG section, version
   bumps, the tag, images and a GitHub Release.
2. **Disk use at world scale.** Watch it; trim with `LIVE_SIM_AIRCRAFT` or
   `LIVE_RETENTION` if needed.
3. **Per-area history charts** (optional), through a `positions` query by
   area.
4. **The globe interactions aren't tested automatically** (the tests replace
   the 3D globe): the area ring, Earth clicks and the intro. They were
   checked by eye.
5. Still open from M6: the adsb.lol TLS timeouts, and the uid 65532 bind
   mount on Linux.
