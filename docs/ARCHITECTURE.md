# Architecture

Contrail is a **modular monolith split into processes by workload**: one Go
module and one PostgreSQL database, run as a few small processes that each
do one job. The why behind each choice is in [DECISIONS.md](DECISIONS.md);
the behaviour of each part is pinned down in [specs/](specs/).

## The processes

```mermaid
flowchart LR
    subgraph sources[Data sources]
        OA[OurAirports CSV]
        OF[OpenFlights CSV]
        ADSB[adsb.lol API]
        SIM[replay simulator]
    end

    subgraph compose[Docker Compose]
        IMP[importer<br/>one-shot]
        MIG[migrate<br/>one-shot]
        POL[poller<br/>exactly one]
        DB[(PostgreSQL<br/>+ PostGIS)]
        API[api<br/>REST + SSE]
        WEB[web<br/>nginx]
        PROM[Prometheus]
        GRAF[Grafana]
    end

    B[Browser]

    OA & OF --> IMP --> DB
    MIG --> DB
    ADSB & SIM --> POL
    POL -- "write tx + pg_notify" --> DB
    DB -- "queries, LISTEN" --> API
    B --> WEB -- "/api/*" --> API
    PROM -. scrape .-> API & POL
    GRAF -.-> PROM
```

| Process | Job | Lifecycle | Port (published on localhost only) |
|---|---|---|---|
| `db` | PostgreSQL 17 with PostGIS and `pg_trgm` | always on | 5432 |
| `migrate` | Applies the goose migrations, then exits | one-shot, before everything | none |
| `importer` | Downloads OurAirports and OpenFlights and loads them in one transaction per run | one-shot | none |
| `api` | REST API, the data cache and the live stream hub | stateless, can scale out | 8080; metrics on 9091, internal (Prometheus only) |
| `poller` | Fetches live positions, filters them, writes them and signals the API | **exactly one** (advisory lock) | none; metrics on 9092, internal |
| `web` | nginx: the built React app, and a proxy for `/api/*` | stateless | 3000 |
| `prometheus`, `grafana` | Metrics and dashboards (profile `observability`) | optional | 9090, 3001 |
| `tunnel` | `cloudflared` quick tunnel to `web`'s port 8081, for a shared demo link (profile `tunnel`, started by `scripts/share.ps1`) | optional | none (outbound only) |

- **The api and the poller never call each other.** They share the database
  only. The poller commits a poll and sends `pg_notify('positions')`, and
  the API's `LISTEN` connection hears it.
- **Images:** the Go binaries are static and run on `distroless/static` as
  `nonroot`. The web image is nginx serving the Vite build.

## Inside the backend: package layers

Arrows mean "imports". Go forbids import cycles, so this is a strict
hierarchy.

```
cmd/api  cmd/poller  cmd/importer  cmd/migrate      entry points: flags, config, wiring
   │         │
internal/app │                                       composition root: the only place
   │         │                                       that builds every concrete type
internal/httpapi                                     HTTP: routes, params, errors, SSE
   │         │
airports airlines connections stats countries       domains (they never import each other)
datacache  live  live/stream  poller                live/{adsblol,opensky,privacy,recording} → live
   │
model  store  cursor  clock  metrics  db  httpcache leaves: import nothing of ours
```

Beside the layers: `config` (reads the environment; imports `live` for
the bounding-box type, see [decision 8](DECISIONS.md)), `importer` (the dataset
loader behind `cmd/importer`), `migrations` (the goose SQL) and `testdb`
(test helpers that start PostGIS).

- **The consumer declares the interface.** `httpapi.Services` holds
  `AirportService`, `LiveStream` and the rest, declared in `httpapi`. Domains
  return concrete types, and the handler tests plug in fakes.
- **Data access is generated.** `store` is sqlc output from the SQL in
  `store/queries/`. Queries are plain SQL, checked at build time, with no
  ORM.
- **One shared data layer** is the main coupling: every domain uses `store`
  over one schema. It's the first thing a split into services would have
  to untangle.

## Static data: import, then read

1. **The importer** downloads the CSVs, cleans them (placeholder airlines,
   codes, codeshares) and loads them in **one transaction**, recording an
   `import_runs` row with counts and issues. A failed run changes nothing.
2. **The API** answers airport and airline lookups with SQL: trigram
   indexes for search (a GiST nearest-neighbour walk for broad words like
   "air"), and PostGIS `ST_DWithin` on `geography` for "nearby".
3. **The data cache** (`datacache`) holds one immutable snapshot per data
   version: the stats results and the connections graph (an adjacency map
   for up to 2-stop searches). A new import is detected and the snapshot
   rebuilt in the background. Readers swap to it atomically.
4. **ETags** are `"d<data version>-<build>"`: the build id is part of the
   tag, so a deploy invalidates browser caches even when the data is the
   same. A matching `If-None-Match` turns a 200 into a 304 with no body.
   Matching is RFC 9110's *weak* comparison (the one the spec prescribes
   for `If-None-Match`), so a proxy that weakens the tag to `W/"…"`
   still gets its 304.

## Live data: poll, store, push

A *picture* is the current set of aircraft: each one's latest position,
read from the database once per poll and shared, unchanged, by every
client.

```mermaid
sequenceDiagram
    participant S as Source (adsb.lol / replay)
    participant P as poller
    participant DB as PostgreSQL
    participant H as api: stream hub
    participant B as Browsers (SSE)

    loop every LIVE_POLL_INTERVAL (backs off after failures)
        P->>S: Fetch(area)
        S-->>P: snapshot
        P->>P: validate, privacy filter, record?
        P->>DB: one tx: poll_runs, aircraft upsert, positions COPY, pg_notify
        DB-->>H: NOTIFY (delivered at commit)
        H->>DB: read the picture once
        H->>B: per-client filter, cached encoding, SSE frame
    end
```

- **Tables:** `aircraft` is the current state (one row per aircraft),
  `positions` is the history (daily partitions, dropped after
  `LIVE_RETENTION`), and `poll_runs` records each poll's outcome.
- **The poller** runs alone (a PostgreSQL advisory lock), paces itself
  (backoff on errors, `Retry-After`, daily request budgets) and drops
  privacy-programme aircraft before anything is stored.
- **The hub** keeps an immutable `Picture` behind an `atomic.Pointer`.
  Clients choose a box or a circle (`lat`, `lon`, `radius_km`), filtered
  in memory. The poller collects as wide as the source allows (the whole
  world with `replay`).
- **The browser** draws the planes as one three.js `InstancedMesh` and
  extrapolates their motion between polls.

## Failure modes

| What fails | What happens |
|---|---|
| A poll fails or is rate-limited | `poll_runs` records it; the poller backs off and retries; `/live/status` turns `delayed`, then `down`; the page keeps the last picture |
| A second poller starts | It waits for the advisory lock and polls only if the first one dies |
| The API's `LISTEN` connection drops | The hub reconnects with backoff and refreshes; streams carry on. A 60 s timer refreshes anyway |
| A client stops reading | Its buffer of 4 pictures fills and the hub drops it; its blocked write is cut at once. The browser reconnects to a fresh picture |
| Too many stream clients | `503` with `Retry-After: 10` beyond `LIVE_STREAM_MAX_CLIENTS` |
| An import fails | Its transaction rolls back; the API keeps serving the previous data and snapshot |
| The data snapshot rebuild fails | The old snapshot stays; the error is counted in `contrail_cache_rebuilds_total` |
| Shutdown | `RegisterOnShutdown` closes the hub, which ends every stream, so `Shutdown` can finish |

## Observability

- **Prometheus metrics** on separate ports (9091 api, 9092 poller), never
  proxied by nginx: requests by route, latency histograms, the pgx pool,
  Go runtime, data-cache rebuilds, poll outcomes, upstream requests,
  privacy drops, stream clients and drops.
- **Six Grafana dashboards**, generated from code
  (`observability/grafana/gen_dashboards.py`).
- **Structured logs** (`log/slog`, JSON), one line per request; secrets go
  through a `Secret` type that never prints its value.
- **k6 load tests** stream their results into the same Grafana.

## Testing

| Level | What | Where |
|---|---|---|
| Unit | Pure logic: parsing, geometry, pacing, ETag rules, filters | next to the code (`*_test.go`) |
| Integration | Real PostgreSQL via Testcontainers (`postgis/postgis`), real migrations | `internal/*` |
| End to end | The real binaries (`api`, `poller`, `importer`) as subprocesses, black-box | `backend/test/e2e` |
| Web | Vitest + Testing Library; the 3D globe is replaced by plain HTML | `web/src/**/*.test.ts(x)` |

- **The e2e tests are written by a separate tester agent from the spec
  only,** without seeing the implementation, so they test the contract,
  not the code's own assumptions.
- **CI** runs gitleaks, `go vet`, golangci-lint, `go test -race`, the web
  lint, typecheck, tests and build, the contract checks (Redocly, generated
  types, `sqlc diff`), the image builds and commit-message rules.
