# Contrail: project plan (draft for approval)

Option **C (hybrid)**:
- **Core:** a static route-network explorer. Airports come from OurAirports, airlines and routes from OpenFlights, and geographic queries run in PostGIS.
- **Live layer:** a later milestone showing live aircraft positions. It starts with simulated traffic on the real route network (the `replay` source), and OpenSky / adsb.lol are added as live sources behind one interface. Recorded real snapshots can later be a second replay mode (kept local, never committed: OpenSky's terms limit redistribution).

Diagrams are in Mermaid. GitHub renders them natively. In VS Code, install the
"Markdown Preview Mermaid Support" extension to see them in the preview.

---

## 1. Architecture

```mermaid
flowchart LR
    user([Browser])

    subgraph compose[Docker Compose]
        web["web<br/>nginx + React build"]
        api["api<br/>Go net/http"]
        poller["poller<br/>Go, live layer"]
        migrate["migrate<br/>one-shot: goose up"]
        importer["importer<br/>one-shot: load static data"]
        db[("PostgreSQL + PostGIS")]
    end

    subgraph ext[External sources]
        ourair[OurAirports CSV]
        oflights[OpenFlights CSV]
        opensky[OpenSky API]
        adsblol[adsb.lol API]
        replay[(Recorded replay files)]
    end

    user -->|HTTPS| web
    web -->|"/api/* proxy"| api
    api -->|pgx, sqlc| db
    api -.->|LISTEN positions| db
    migrate --> db
    importer -->|COPY| db
    ourair --> importer
    oflights --> importer
    poller -->|batch insert + NOTIFY| db
    opensky --> poller
    adsblol --> poller
    replay --> poller
```

**Key points**
- **One process per job.**
  - `api` serves requests.
  - `poller` is the only process that calls external live APIs.
  - `importer` and `migrate` run once and exit.
- **Browsers never touch upstream APIs.** All live data goes through one poller, which keeps rate limits under control.
- **The poller tells the API about new data through Postgres LISTEN/NOTIFY.**
  - After each batch insert, the poller sends a notification through Postgres.
  - The API listens for it and pushes the update to browsers over SSE.
  - No message broker (an extra queue service) is needed.
- **Startup order** is enforced with `depends_on: service_completed_successfully`: db → migrate → importer → api.

---

## 2. Data sources and licenses

| Data | Source | License / limits | Notes |
|---|---|---|---|
| Airports, countries, regions | OurAirports | Public domain (verify in M1) | Maintained, better than OpenFlights airports |
| Airlines, routes, aircraft types | OpenFlights | ODbL: attribution + share-alike on the DB | Routes frozen ~2014, labeled "historical network" in the UI |
| Live positions (the real source we run) | adsb.lol | ODbL 1.0: attribution; 500 requests/day per IP without a key | A circle of up to 250 nm per request, so one region at a time |
| Live positions (built, not run) | OpenSky REST | Research and non-commercial; **automated or operational use needs a prior written agreement** (decided in M6, 2026-12-17) | Client tested against fakes only; credentials in `.env` only |
| Live positions (default for dev/test) | Simulated replay, or local recordings | Ours | Zero quota used |

**Attribution:** the ODbL and OpenSky attributions go in the app footer and the README.

---

## 3. Backend (Go) layout

```text
backend/
  cmd/
    api/         main: wiring, HTTP server, graceful shutdown
    importer/    main: download, check, clean, COPY
    poller/      main: live ingestion loop (M5)
    migrate/     main: goose with embedded migrations
  internal/
    config/      env parsing, typed Config struct
    db/          opens the pgx pool
    store/       sqlc-generated code + queries/*.sql
    migrations/  goose SQL files (embedded with go:embed)
    app/         wires store -> services -> httpapi into one handler
    httpapi/     handlers, parameter parsing, problem+json, error mapping
    model/       response structs, rounding, generic pagination
    cursor/      opaque, checksummed keyset cursors
    countries/   service
    airports/    service: search, nearby, detail, destinations
    airlines/    service: search, detail, network
    stats/       aggregates for charts (M4)
    importer/    CSV parsing, cleaning, matching, load report
    live/        PositionSource interface, opensky/, adsblol/, replay/ (M5+)
    live/stream/ hub: fan-out to connected browsers (M7)
    testdb/      migrated PostGIS for tests + fixtures
  test/e2e/      black-box tests that run the real binaries
```

> The layout was updated after M2: routes live inside `airports` and
> `airlines`, and sqlc code sits in `store` rather than `db`.

```mermaid
flowchart TB
    cmdapi[cmd/api] --> app --> httpapi
    cmdapi --> config
    httpapi --> countries & airports & airlines
    httpapi --> model & cursor
    countries & airports & airlines --> store[internal/store sqlc]
    cmdpoller[cmd/poller] --> live --> store
    cmdimp[cmd/importer] --> importer -->|pgx CopyFrom| pg[(PostGIS)]
    store --> pg
```

**Choices**
- **Router:** standard library `net/http`, using the method and path patterns added in Go 1.22 (`GET /airports/{code}`). No dependency is needed. chi is the alternative if we want its extra middleware.
- **Database access:** pgx connection pool. Queries are written in plain SQL, and sqlc generates type-safe Go functions from them, so there's no ORM.
- **Migrations:** goose, with SQL files embedded in the binary.
- **Logging:** the standard library's `log/slog`, producing JSON logs.
- **Errors in API responses:** RFC 9457 `application/problem+json`, a standard JSON shape for error responses.
- **Configuration:** environment variables only. `.env.example` is committed and `.env` is git-ignored.

**Go idioms by milestone** (explained when first used)

| Milestone | Idioms |
|---|---|
| M0 | Package layout, `internal/`, explicit wiring in `main` |
| M1 | Errors as values, wrapping with `%w`, `errors.Is` / `errors.As`, `io.Reader` streaming |
| M2 | Small interfaces defined where they're used, `context` per request, `httptest` |
| M5 | Goroutines, channels, `select`, tickers, cancellation with `context`, `sync`, the race detector |

---

## 4. Database schema

```mermaid
erDiagram
    countries ||--o{ airports : has
    countries ||--o{ airlines : based_in
    airlines  ||--o{ routes : operates
    airports  ||--o{ routes : "source of"
    airports  ||--o{ routes : "destination of"
    aircraft  ||--o{ positions : reports
    import_runs ||--o{ import_issues : logs

    countries {
        char2 code PK
        text name
        text continent
    }
    airports {
        bigint id PK
        text ident "OurAirports ident"
        text iata "nullable, unique"
        text icao "nullable"
        text name
        text type "large, medium, small..."
        text city
        char2 country_code FK
        int elevation_ft
        geography location "Point 4326, GiST index"
    }
    airlines {
        bigint id PK "OpenFlights id"
        text name
        text iata
        text icao
        text callsign
        char2 country_code FK
        bool active
    }
    routes {
        bigint id PK
        bigint airline_id FK
        bigint src_airport_id FK
        bigint dst_airport_id FK
        bool codeshare
        int stops
        text_array equipment
        double distance_km "computed on import"
    }
    aircraft_types {
        text iata PK
        text icao
        text name
    }
    import_runs {
        bigint id PK
        text source
        text checksum
        timestamptz started_at
        timestamptz finished_at
        int rows_loaded
        int rows_rejected
    }
    import_issues {
        bigint id PK
        bigint run_id FK
        text kind "unmatched airport, duplicate..."
        text raw_row
    }
    aircraft {
        char6 icao24 PK
        text callsign
        text origin_country
        timestamptz first_seen
        timestamptz last_seen
    }
    positions {
        char6 icao24 PK
        timestamptz observed_at PK "partitioned by day"
        geography location
        real baro_altitude_m
        real velocity_ms
        real heading_deg
        bool on_ground
        text source
    }
    poll_runs {
        bigint id PK
        text source
        timestamptz polled_at
        text status
        int credits_remaining
        int aircraft_count
    }
```

**Notes**
- **Search indexes:**
  - GiST index on `airports.location`. (`routes.path` was dropped in the contracts: react-globe.gl draws arcs from the two endpoints.)
  - `pg_trgm` index on airport names, for type-ahead search with tolerance for typos.
- **Matching OpenFlights routes to OurAirports airports:** routes match airports by IATA, then ICAO. Rows that don't match go to `import_issues` instead of being silently dropped.
- **`positions` table:**
  - Partitioned by day. The poller creates tomorrow's partition and drops partitions older than N days (default 7).
  - Dropping a whole partition is instant, unlike `DELETE`.
- **`poll_runs`** records each poll's status and remaining credits. It feeds a "live source health" chart.

---

## 5. Import pipeline (M1)

```mermaid
flowchart LR
    dl[Download CSVs] --> sum{Checksum changed?}
    sum -- no --> skip[Skip, log]
    sum -- yes --> parse[Stream parse<br/>handle \N, encodings]
    parse --> clean[Clean + validate]
    clean --> match[Match routes to airports<br/>IATA then ICAO]
    match --> stage[COPY into staging tables]
    stage --> tx[One transaction:<br/>upsert into real tables<br/>compute distance and path in PostGIS]
    tx --> report[import_runs + import_issues]
```

- **Re-running is safe:** running it twice gives the same database.
- **Either all of it lands or none of it does:** each source is swapped in within one transaction.
- Raw downloads go in `data/`, which is git-ignored.

---

## 6. Live layer (M5–M7)

> Behaviour for M5 is pinned down in `docs/specs/live-ingestion.md`. Decisions: simulated replay first (recorded replay later, local only); 48 h retention by default (a laptop-sized hot tier, where a real service would also keep downsampled and cold history); a current-state `aircraft` table serves "where are the planes now", and `positions` keeps the history for tracks.

```go
// internal/live
type PositionSource interface {
    Fetch(ctx context.Context, area BBox) (Snapshot, error)
    Name() string
}
// Implementations: opensky.Client, adsblol.Client, replay.Source.
// Chosen by LIVE_SOURCE=replay|opensky|adsblol. Default: replay.
```

```mermaid
sequenceDiagram
    participant T as Ticker
    participant P as poller
    participant S as PositionSource
    participant DB as Postgres
    participant A as api (SSE hub)
    participant B as Browsers

    loop every interval (adaptive)
        T->>P: tick
        P->>S: Fetch(ctx, region bbox)
        alt 200 OK
            S-->>P: snapshot + credits remaining
            P->>DB: batch insert positions, upsert aircraft
            P->>DB: insert poll_runs
            P->>DB: NOTIFY positions, snapshot id
            DB-->>A: notification
            A->>DB: read latest snapshot in bbox
            A-->>B: SSE event
        else 429 Too Many Requests
            S-->>P: retry-after
            P->>P: back off, slow interval
        end
    end
```

**Rate-limit safety**
- One poller in total.
- Replay is the default source.
- The poller asks for a region, not the whole world. The default is Europe and the Middle East, set in config.
- The poll interval adapts to the remaining-credits header.
- The poller backs off on HTTP 429 and never retries in a tight loop.

---

## 7. API (v1)

> The full contract for the static endpoints (wave 1) is in `api/openapi.yaml`. `/connections` and `/stats/*` are specified in the wave 2 contract (behaviour in `docs/specs/connections.md`, `stats-cache.md` and `observability.md`), and `/live/*` in wave 3.

All endpoints are under `/api/v1`, return JSON, and report errors as problem+json. Pagination uses a cursor: each page returns a token for the next one, which stays stable as data changes.

The contract lives in `api/openapi.yaml`. TypeScript types for the frontend are generated from it. Independent tester agents also write tests from it without seeing the implementation.

| Method | Path | Purpose |
|---|---|---|
| GET | `/healthz`, `/readyz` | Liveness / DB readiness |
| GET | `/countries` | Countries with airports (for filters) |
| GET | `/airports?q=&country=&type=&cursor=` | Search airports (trigram) |
| GET | `/airports/{code}` | Airport detail (IATA or ICAO) |
| GET | `/airports/{code}/routes?direction=out\|in` | Destinations from or to an airport, grouped per airport pair with their airlines |
| GET | `/airports/nearby?lat=&lon=&radius_km=` | PostGIS `ST_DWithin` |
| GET | `/airlines?q=&country=&active=&cursor=` | Search airlines |
| GET | `/airlines/{id}` | Airline detail (numeric id: airline IATA codes are reused) |
| GET | `/airlines/{id}/routes` | Airline network |
| GET | `/connections?from=&to=&max_stops=&max_detour=&same_airline=` | Direct + 1–2 stop itineraries, by distance and detour factor |
| GET | `/stats/airports/top?by=routes\|destinations\|airlines` | Chart data |
| GET | `/stats/routes/distance-histogram` | Chart data |
| GET | `/stats/countries?by=` | Chart data |
| GET | `/stats/network` | Busiest airports as points for the empty Explore globe |
| GET | `/live/aircraft?bbox=` | Current aircraft in a bounding box |
| GET | `/live/aircraft/{icao24}/track?since=` | Recent track (LineString) |
| GET | `/live/stream?bbox=` | SSE stream of snapshots |
| GET | `/live/stats/airborne?from=&to=` | Airborne count over time |
| GET | `/live/status` | Active source, last poll, credits left |

---

## 8. Frontend

- **Base:** Vite + React + TypeScript.
- **Data fetching:** TanStack Query, which handles caching and loading states.
- **Tables:** TanStack Table.
- **Routing:** React Router.
- **Styling:** plain CSS modules with our own visual design. Nothing copied from Skyscanner or Flightradar24.

**Pages**
- Explore: globe plus search.
- Airport detail.
- Airline detail.
- Connections.
- Stats.
- Live (M7).

**Library options (you pick)**

| Globe | Pros | Cons |
|---|---|---|
| **react-globe.gl** (three.js) | Simplest, arcs and points built in, looks good | Less map detail, can get heavy with tens of thousands of points |
| **MapLibre GL JS** (globe projection) | Real map with zoom to street level, fast with many points, open source | Needs a free tile source (e.g. OpenFreeMap), more setup |
| **deck.gl** (GlobeView) | Best for very large point and arc layers | GlobeView is less polished, steeper learning curve |
| **CesiumJS** (resium) | Most realistic 3D Earth | Heavy bundle, overkill here |

| Charts | Pros | Cons |
|---|---|---|
| **Recharts** | Simple, made for React, enough for our charts | Slows down with very large datasets |
| **Apache ECharts** | Powerful, fast, rich chart types | Configuration-object API, bigger bundle |
| **visx** | Full control (D3 primitives) | More code per chart |

**Recommendation:**
- **react-globe.gl:** simple and good-looking, and since frontend matters less to you, it's the safest choice.
- **Recharts:** for the same reason.
- If the live layer struggles with many aircraft, MapLibre is the upgrade path.

---

## 9. Testing and CI

- **Go unit tests:**
  - Table-driven tests (one test looping over a list of cases).
  - `httptest` for handlers.
  - A fake upstream server for the OpenSky and adsb.lol clients.
- **Integration tests:** Testcontainers with the PostGIS image. They cover migrations, the importer on a small fixture dataset, and the SQL queries.
- **Race detector:** `go test -race` on everything, which matters for the poller and the SSE hub.
- **Frontend:** Vitest for logic, plus typecheck and a production build. A Playwright smoke test comes later.
- **Independent tester agent per feature:** it writes tests from `openapi.yaml` and the feature spec, without seeing the implementation.
- **CI (GitHub Actions)**, on every push and PR:
  - `go vet`, `golangci-lint`, `go test -race`
  - check that the sqlc-generated code is up to date
  - web lint, typecheck, test and build
  - `docker compose build`
  
  On tags: build release images. I check every CI run on each commit, tags included.

---

## 10. Milestones

```mermaid
flowchart LR
    M0[M0 Skeleton] --> M1[M1 Static import] --> M2[M2 Core API] --> M3[M3 Frontend base] --> M4["M4 Connections + charts<br/>release v0.1.0"]
    M4 --> M5[M5 Live ingestion, replay] --> M6[M6 OpenSky + adsb.lol] --> M7["M7 Live UI, SSE<br/>release v0.2.0"] --> M8["M8 Polish<br/>release v1.0.0"]
```

| # | Milestone | Deliverable |
|---|---|---|
| M0 | Skeleton | Repo, Compose (PostGIS, api, web), goose, `/healthz`, CI green, CHANGELOG |
| M1 | Static import | Importer, schema, data-quality report, Testcontainers tests |
| M2 | Core API | Airports, airlines, routes, nearby, search, pagination, openapi.yaml |
| M3 | Frontend base | Globe with route arcs, tables, airport and airline pages |
| M4 | Connections + charts | Connection search (SQL recursive CTE vs in-memory graph, benchmarked), stats endpoints, charts, a network overview for the globe, an in-process data cache with ETags, Prometheus metrics with Grafana dashboards (opt-in Compose profile), an API load test (k6 in TypeScript, results in the M4 report). **v0.1.0** |
| M5 | Live ingestion | `PositionSource`, simulated replay source, poller (advisory lock, adaptive pacing, backoff), daily partitions with 48 h retention, `poll_runs`, current-state `aircraft` table, `/live/status` and `/live/aircraft`, poller metrics and dashboard |
| M6 | Live sources | OpenSky (OAuth2) + adsb.lol clients, credit-aware pacing, 429 handling, privacy filter (PIA/LADD, opt-out file), recorded replay. Spec: `docs/specs/live-sources.md` |
| M7 | Live UI | LISTEN/NOTIFY → SSE hub (`/live/stream`, `/live/snapshot`), tracks, history; Live page with instanced plane silhouettes, extrapolated motion, info panel, table, live charts; an area filter (point and radius) with the world collected by default. Spec: `docs/specs/live-ui.md`. **v0.2.0** |
| M8 | Polish | README with architecture and screenshots, ARCHITECTURE and DECISIONS docs. (Prometheus and Grafana moved to M4.) **v1.0.0** |

**Where subagents help**
- In M3, frontend pages can be built in parallel with M2 once `openapi.yaml` is agreed.
- An independent tester runs per milestone.

I'll tell you the expected cost before starting any of them.

---

## 10b. Continuous deployment (later)

- **Now:** none. CI builds the images on every push.
- **At v0.1.0:** a release workflow. On a version tag, it publishes the images to GitHub Container Registry (ghcr.io) and creates a GitHub Release.
- **After v0.1.0 (your decision):** optionally a live demo deployment. Choose a host (a VPS running Compose, Fly.io or Render) and the cost. Going public with a demo needs your approval.

## 11. Decisions

1. **Globe library:** react-globe.gl
2. **Chart library:** Recharts
3. **Router:** standard library `net/http`
4. **Spec-first OpenAPI:** yes
5. **Live region default:** Europe + Middle East until M7; since then the whole world, with each visitor choosing an area (see `docs/DECISIONS.md` #20)
6. **Repo:** a **public** monorepo named `contrail`, with gitleaks in CI and GitHub push protection for secrets

---

## 12. Agent team

The lead (Claude) builds the foundation in the open. Agents then build modules in parallel against the agreed contracts. Each agent works in its own git worktree (a separate checkout of the repo) on its own branch, so they never touch each other's files.

```mermaid
flowchart TB
    subgraph W0["Wave 0: lead only"]
        L0["M0 skeleton + contracts:<br/>migrations / schema, openapi.yaml,<br/>package layout, PositionSource interface"]
    end
    subgraph W1["Wave 1: static core"]
        A1["importer agent (M1)"]
        A2["api agent (M2)"]
        A3["web agent (M3)<br/>against a mock API"]
        T1["tester agent<br/>black-box tests from openapi.yaml + spec"]
    end
    subgraph W2["Wave 2: connections + charts"]
        A4["connections agent (M4 backend)"]
        A5["charts agent (M4 web)"]
        T2[tester agent]
    end
    subgraph W3["Wave 3: live layer"]
        A6["poller + replay agent (M5)"]
        A7["live sources agent (M6)"]
        A8["live UI agent (M7)"]
        T3[tester agent]
    end
    L0 --> W1 --> R1{"lead: integrate,<br/>run tests, PR"} --> W2 --> R2{lead} --> W3 --> R3{lead}
```

**Rules for the team**
- The lead owns the contracts: `openapi.yaml`, the migrations and the Go interfaces. An agent that needs a contract changed asks the lead instead of editing it.
- Testers never see the implementation. They work from the spec only.
- At the end of each wave, the lead merges the branches, runs every test, fixes integration issues, and prepares one PR per module for the user.
- The lead never commits or pushes without the user's OK, as before.
- Every module gets a short explainer in `docs/modules/`: what was built, why, the Go idioms used, and self-test questions. The module's agent writes it and the lead reviews it. Each one should be readable in one sitting.
- Every milestone ends with a report in `docs/reports/`: what was done, problems that came up, the solutions found, and what changed from this plan. The lead writes it, and this plan is updated to match.
