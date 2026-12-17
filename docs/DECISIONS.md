# Decisions

Short records of the choices that shaped Contrail: the context, what was
chosen, what else was considered, and what it costs. The newest are at the
bottom. The details live in the [specs](specs/) and the milestone
[reports](reports/). M1–M8 are the milestones of the [plan](PLAN.md):
M1–M4 the route explorer (v0.1.0), M5–M7 the live layer (v0.2.0), M8
the polish for v1.0.0.

## Product and stack

### 1. A route explorer first, then a live layer
- **Context:** the brief could mean flight search (routes and airlines) or
  live tracking (aircraft positions).
- **Decision:** both (the PLAN's "option C, hybrid"), in that order. A static route-network explorer on
  open datasets (M1–M4, v0.1.0), then live positions (M5–M7, v0.2.0).
- **Alternatives:** only one of the two.
- **Consequences:** two different data problems in one app: a batch
  import with reference data, and a continuous stream with retention.

### 2. Go for the backend
- **Context:** a portfolio project meant to show backend and systems work
  beyond Python. The original brief said Spring Boot.
- **Decision:** Go, with the standard library's `net/http` router
  (Go 1.22+ patterns), pgx, sqlc and goose.
- **Alternatives:** Java with Spring Boot; Go with chi or a framework; an
  ORM such as GORM.
- **Consequences:** few dependencies and explicit code, with no reflection
  magic. sqlc keeps SQL as SQL and checks it at build time.

### 3. Spec-first API
- **Context:** the backend, the web app and the testers were built in
  parallel.
- **Decision:** `api/openapi.yaml` is the contract. TypeScript types are
  generated from it, and CI fails if they drift.
- **Alternatives:** code-first, generating the spec from handlers.
- **Consequences:** the frontend could build against mocks before the API
  existed, and testers wrote tests from the contract alone.

### 4. PostgreSQL with PostGIS
- **Context:** airports are points, searches are fuzzy, and live data is
  geographic.
- **Decision:** PostgreSQL 17 with PostGIS (`geography` points,
  `ST_DWithin`) and `pg_trgm` (fuzzy name search).
- **Alternatives:** a search engine, or plain lat/lon columns.
- **Consequences:** one database does relational data, geography and text
  search.

### 5. React with react-globe.gl and Recharts
- **Context:** frontend matters less here than the backend. It should be
  solid but simple.
- **Decision:** React with TypeScript, Vite, TanStack Query and Table,
  react-globe.gl (three.js) for the globe, Recharts for the charts.
- **Alternatives:** CesiumJS or deck.gl for the globe; ECharts or
  Chart.js.
- **Consequences:** a small amount of code for a 3D globe. For thousands of
  live planes we dropped below the library to three.js directly (decision 19).

## Architecture

### 6. A modular monolith split by workload
- **Context:** the parts have different lifecycles. The live poller must
  run exactly once; the API is stateless; imports and migrations run once
  and exit.
- **Decision:** one Go module and one database, run as separate processes
  (`api`, `poller`, `importer`, `migrate`) that share packages and talk
  only through the database.
- **Alternatives:** microservices (a database per service, calls over the
  network); a single process.
- **Consequences:** the useful isolation (a poller crash or backoff never
  touches the API) without network calls between services, data copies
  or distributed transactions. The shared `store` package and schema are
  the coupling a future split would have to undo. See
  [ARCHITECTURE.md](ARCHITECTURE.md).

### 7. Consumer-side interfaces and one composition root
- **Context:** handlers must be testable without a database.
- **Decision:** `httpapi` declares the interfaces it needs
  (`AirportService`, `LiveStream`). Only `internal/app` builds the
  concrete types, and the tests use the same wiring.
- **Consequences:** handler tests run on fakes; the e2e and integration
  tests exercise exactly the production wiring.

### 8. Keep `config` depending on `live`
- **Context:** `config` imports `live` to parse and validate `LIVE_BBOX`
  and the source name.
- **Decision:** keep it (M8).
- **Alternatives:** copy the box type into `config`, or validate later in
  `cmd/poller`.
- **Consequences:** a bad setting is a startup error with a clear message.
  The dependency is on a small domain type, not on behaviour.

## Static data

### 9. One transaction per import, recorded
- **Context:** the datasets are messy (placeholder airlines, missing
  codes, codeshares).
- **Decision:** clean while importing and load everything in one
  transaction, with an `import_runs` row holding counts and issues.
- **Consequences:** a failed import changes nothing; the data version is
  the latest successful run.

### 10. In-memory snapshots per data version, and ETags from it
- **Context:** stats and multi-stop connections are expensive to compute
  but change only with a new import.
- **Decision:** `datacache` keeps one immutable snapshot (stats results,
  the connections graph as an adjacency map) per data version, rebuilt in
  the background. ETags are `"d<version>-<build>"`, and `If-None-Match`
  uses RFC 9110's weak comparison.
- **Alternatives:** query on every request; a cache such as Redis.
- **Consequences:** fast reads with no extra service; memory holds one
  graph.

### 11. A probe chooses the airport search plan
- **Context:** broad words ("air") took ~200 ms, because a trigram filter
  matched thousands of rows.
- **Decision:** a cheap capped count picks between the plain query and a
  GiST nearest-neighbour walk over expression indexes (`lower(name)`).
- **Consequences:** ~20 ms for broad words, with results unchanged
  ([report](reports/perf-airport-search.md)).

## Live data

### 12. A deterministic simulator first
- **Context:** live APIs have quotas and terms, and tests need
  reproducible traffic.
- **Decision:** `LIVE_SOURCE=replay` flies a deterministic fleet on the
  real route network. It's the default and what CI uses.
- **Consequences:** the whole live pipeline works with no external calls.

### 13. adsb.lol is the real source; OpenSky is built but not run
- **Context:** OpenSky's terms require a prior written agreement for any
  automated use of its REST API, even internal.
- **Decision:** run adsb.lol (ODbL, keyless). OpenSky stays implemented,
  with OAuth2 client credentials, and is tested against fakes only.
- **Consequences:** real data respects every licence. adsb.lol serves a
  250 nm circle per request.

### 14. Privacy before storage
- **Context:** owners in the FAA PIA and LADD programmes ask not to be
  tracked publicly.
- **Decision:** drop those aircraft, plus a local opt-out list, before
  anything is stored or recorded.
- **Consequences:** nothing private reaches the database, logs or
  recordings.

### 15. 60 s polls, daily partitions, 48 h retention
- **Context:** a laptop's disk; position rows add up quickly.
- **Decision:** one poll a minute, `positions` partitioned by day and
  dropped after 48 h, and a current-state `aircraft` table for "now".
- **Consequences:** tracks for the last 2 days. A real service would add
  downsampled and cold tiers.

### 16. LISTEN/NOTIFY, not a message broker
- **Context:** the API must learn about each poll.
- **Decision:** the poller sends `pg_notify` inside its write transaction,
  which is delivered at commit. The API listens on a dedicated
  connection, with a 60 s timer as a fallback.
- **Alternatives:** Redis or NATS; polling the database.
- **Consequences:** no extra service, and a notification never arrives
  before its data.

### 17. Server-Sent Events with whole snapshots
- **Context:** data flows one way, server to browser.
- **Decision:** SSE (`/live/stream`); each `snapshot` event is the whole
  picture for the client's filter, never a diff.
- **Alternatives:** WebSockets; polling `/live/aircraft`.
- **Consequences:** plain HTTP through nginx, browser reconnects for free,
  and a missed event loses nothing.

### 18. One read per poll; filter per client; drop slow clients
- **Context:** hundreds of clients must not mean hundreds of queries, and
  one slow client must not stall the rest.
- **Decision:** the hub reads the picture once per poll, filters it in
  memory per client (encodings cached per filter), and drops a client
  whose 4-picture buffer is full, cutting its blocked write at once.
- **Consequences:** the cost per client is a filter and a write; a dropped
  browser reconnects to a fresh picture.

### 19. Planes as one instanced mesh, moving between polls
- **Context:** thousands of planes; react-globe.gl makes one object each.
- **Decision:** one three.js `InstancedMesh` (one draw call), coloured by
  altitude, with positions extrapolated along heading and speed for up to
  twice the poll gap (at most 10 minutes).
- **Consequences:** smooth motion at a 60 s poll rate. Picking is done by
  raycasting against the mesh.

### 20. Collect everything, view a part
- **Context:** a fixed polled area meant changing `.env` to see elsewhere.
- **Decision:** the poller collects as wide as its source allows (the
  whole world with `replay`). Each client picks a point and radius
  (`lat`, `lon`, `radius_km`), filtered by great-circle distance (M7).
- **Alternatives:** a selector that moves the poller (shared state, and a
  write endpoint that needs auth).
- **Consequences:** about 8.6 M position rows and 1.7 GB a day at the
  default world fleet (about 6,000 aircraft, one row each per 60 s poll),
  instead of 0.6 GB for the old Europe area (about 2,000 aircraft). The
  sizing is in the [ingestion spec](specs/live-ingestion.md).

## Process

### 21. Testers who never see the code
- **Context:** tests written by the author share the author's assumptions.
- **Decision:** for each feature a separate agent writes black-box e2e
  tests from the spec alone. They run the real binaries against a real
  PostgreSQL (Testcontainers).
- **Consequences:** contract bugs and spec ambiguities surface early; the
  spec has to be precise.

### 22. Observability as code, opt-in
- **Decision:** Prometheus metrics on separate ports, Grafana dashboards
  generated from Python, all under the Compose profile `observability`.
- **Consequences:** the default stack stays light; dashboards are
  reviewed like code.

### 23. Versions: 0.x per milestone release, 1.0.0 after M8
- **Decision:** Semantic Versioning. Below 1.0.0 each milestone release
  bumps MINOR; 1.0.0 marks the finished, documented project with a frozen
  API.
- **Consequences:** after 1.0.0, a breaking API change needs 2.0.0.
