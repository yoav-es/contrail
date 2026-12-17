# Changelog

All notable changes to this project are documented here.
The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and the project uses [Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added
- `scripts/share.ps1`: shares the running app at a temporary
  `https://….trycloudflare.com` address (a Cloudflare quick tunnel, Compose
  profile `tunnel`), with the address copied and shown as a QR code; Enter
  stops it.
- nginx serves the tunnel on its own internal port (8081), limited per
  visitor (by `CF-Connecting-IP`): 10 requests a second with bursts of 40,
  and at most 4 open live streams. Port 80 (localhost) is unchanged.

## [1.0.0] - 2026-12-17

### Added
- `docs/ARCHITECTURE.md` (the processes, package layers, data flows,
  failure modes, observability and testing) and `docs/DECISIONS.md`
  (23 decision records with their alternatives and costs).
- README screenshots, taken by `scripts/screenshots/run.sh` from the
  running stack in the Playwright Docker image (WebGL drawn on the CPU).
- M8 module explainer and report.
- An MIT licence for the code (the datasets keep their own).

### Changed
- The README is rewritten: what Contrail does, screenshots, how to try it,
  the architecture and key decisions, and how quality is checked.
- Grafana stat panels no longer turn red at 80 (Grafana's default
  threshold): counts are green, and only Staleness (from 180 s), the 5xx
  and k6 failure rates (from 1%) and cache rebuild errors (from 1) turn
  red.
- "Polls by outcome" has fixed colours (ok green, rate_limited orange,
  error red) and is no longer stacked, so a zero series can't hide the
  real one.

### Removed
- The hands-on task T1 (`docs/tasks/T1-etag-match.md`); the matcher it
  described is now implemented.

### Fixed
- `If-None-Match` now follows RFC 9110's weak comparison: lists, `W/`
  tags and malformed entries (skipped), so a browser or proxy that sends a
  weak or listed validator gets its `304`. Before, only an exact match or
  `*` counted.

## [0.2.0] - 2026-12-17

### Added
- Wave 3 contracts (M5): migration for `poll_runs`, the current-state
  `aircraft` table and day-partitioned `positions`; `/live/status` and
  `/live/aircraft` in the OpenAPI spec; behaviour spec for the simulator,
  the poller, retention and poller metrics.
- Live ingestion (M5): the `replay` simulator, a deterministic fleet on the
  real route network; `cmd/poller` (single instance via an advisory lock)
  writing each snapshot in one transaction, with adaptive pacing, backoff,
  daily `positions` partitions, 48 h retention and Prometheus metrics on
  `:9092`. New `LIVE_*` and `POLLER_METRICS_ADDR` settings.
- `GET /api/v1/live/status` and `GET /api/v1/live/aircraft`, uncached
  (`Cache-Control: no-store`).
- Compose `poller` service, a Prometheus `poller` scrape job and a
  "Live ingestion" Grafana dashboard; `/live/aircraft` in the k6 mix.
- M5 module explainer and report.
- Real live sources (M6): `adsblol` (adsb.lol, ODbL; a circle of up to
  250 nm, its own daily request budget) and `opensky` (OAuth2 client
  credentials, credit-aware pacing; built and tested against fakes only,
  because OpenSky's terms require a written agreement for automated use).
- Privacy filter: aircraft in the FAA PIA and LADD programmes, or in a
  local opt-out file, are never stored.
- Recorded replay: `LIVE_RECORD=true` saves filtered snapshots locally,
  and `LIVE_SOURCE=recorded` plays them back.
- Poller metrics for upstream requests, privacy drops, the privacy lists
  and recording, with new Live ingestion dashboard panels.
- M6 spec, module explainer and report.
- Live stream (M7): `GET /api/v1/live/stream` pushes the live picture over
  Server-Sent Events after every poll (LISTEN/NOTIFY into an in-memory
  hub, one database read per poll, slow clients dropped, at most
  `LIVE_STREAM_MAX_CLIENTS`); `GET /api/v1/live/snapshot` serves the same
  picture once.
- `GET /api/v1/live/aircraft/{icao24}/track` (thinned to 5,000 points) and
  `GET /api/v1/live/history` (per-poll counts).
- Area filter: `lat`, `lon` and `radius_km` on the stream and the snapshot
  (great-circle distance; works across the antimeridian).
- The Live page: plane silhouettes on the globe coloured by altitude and
  moving smoothly between polls, an info panel with the track, the feed
  status, a searchable table, three charts and the data attribution. Click
  the Earth or pick a preset and radius to view one area; the area is kept
  in the URL.
- Stream panels on the Live ingestion dashboard; M7 spec, module
  explainer and report.

### Changed
- `LIVE_BBOX` now defaults to the whole world (was Europe and the Middle
  East), so every area can be viewed. Disk use rises to about 1.7 GB a day
  (3.5–5.2 GB at 48 h retention); lower it with `LIVE_SIM_AIRCRAFT`,
  `LIVE_RETENTION` or a smaller box.
- `LIVE_POLL_INTERVAL` now defaults to `60s` (was `30s`), halving disk use
  to about 1.2–1.8 GB at 48 h retention.
- Airport search is about 10× faster for broad words such as "air" (~200 ms
  to ~20 ms): a cheap probe picks between the plain query and a new
  GiST-index walk (migration 00004). Results are unchanged.

### Fixed
- Query strings that Go cannot parse (for example `bbox=1;2;3;4`) are now
  rejected with 400 on every endpoint, instead of having the bad pair
  silently dropped.

## [0.1.0] - 2026-12-16

### Added
- Project skeleton: Go backend (`api`, `migrate`), React web placeholder,
  Docker Compose with PostgreSQL + PostGIS.
- Health endpoints `GET /api/v1/healthz` and `GET /api/v1/readyz`.
- First migration enabling the `postgis` and `pg_trgm` extensions (goose).
- CI workflow: secret scanning (gitleaks), Go vet, lint and tests; web lint,
  typecheck and build; image builds.
- Project plan (`docs/PLAN.md`) and module docs (`docs/modules/`).
- `CONTRIBUTING.md`: Conventional Commits, squash-merged PRs, release and
  tagging steps; commitlint and PR-title checks in CI.

- Static-data schema (migration 00002): countries, airports with PostGIS
  locations, airlines, aircraft types, routes and import bookkeeping.
- OpenAPI contract for the static endpoints: countries, airport search,
  nearby, detail and destinations, airline search, detail and network.
- Typed web API client generated from the OpenAPI spec.
- Test helper that starts a migrated PostGIS, and a small fixture dataset.
- CI `contracts` job: OpenAPI lint and checks that generated code is current.

- Static-data importer (`cmd/importer`): downloads OurAirports and
  OpenFlights, cleans and matches the data, and loads it in one transaction
  with a checksum-based skip and an issue log. Runs as a one-shot Compose
  service.
- Black-box tests that run the real binaries (`backend/test/e2e`).

- Static read API: countries, airport search, nearby, detail and
  destinations, and airline search, detail and network, with fuzzy search,
  opaque keyset cursors and problem+json errors.

- Web frontend: Explore page with a lazy, lightweight 3D globe (WebGL
  check with a fallback notice), airport and airline pages with sortable tables,
  airline search with filters and "Load more" paging, data attribution.

- Wave 2 contracts (M4): `/connections` and `/stats/*` in the OpenAPI spec,
  ETag and `304 Not Modified` on every data endpoint, and behaviour specs
  for connections, stats with the data cache, and observability.

- Connections API (`/connections`): itineraries with up to two stops,
  detour cap and same-airline filter, with two interchangeable engines
  (in-memory graph with A*-style pruning, and SQL), `CONNECTIONS_ENGINE`.
- Stats API: top airports, route distance histogram, country stats and the
  network overview for the globe.
- In-process data snapshot cache, refreshed when a new import succeeds
  (`CACHE_ENABLED`, `CACHE_REFRESH_INTERVAL`); `/readyz` waits for it.
- `ETag`, `Cache-Control` and `304 Not Modified` on every data endpoint;
  the build id comes from the `BUILD_ID` image build argument.
- Prometheus metrics on a separate internal listener (`METRICS_ADDR`,
  default `:9091`): requests, latency, cache, connections search and the
  database pool.
- Observability profile in Compose (`--profile observability`): Prometheus,
  Grafana with five provisioned dashboards, and a k6 load test in
  TypeScript streaming results over OpenTelemetry.
- Web: Stats page (busiest airports, route distance histogram with median
  and p90, top countries; Recharts, lazy-loaded), Connections page (paths
  with up to two stops drawn on the globe), and a network overview on the
  Explore globe when no airport is selected.
- Release workflow: on a version tag, publish the api and web images to
  GitHub Container Registry and create a GitHub Release from the CHANGELOG.

### Changed
- Secret scanning runs the gitleaks CLI over the full history instead of the
  gitleaks GitHub Action.

[Unreleased]: https://github.com/yoav-es/contrail/compare/v1.0.0...HEAD
[1.0.0]: https://github.com/yoav-es/contrail/compare/v0.2.0...v1.0.0
[0.2.0]: https://github.com/yoav-es/contrail/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/yoav-es/contrail/releases/tag/v0.1.0
