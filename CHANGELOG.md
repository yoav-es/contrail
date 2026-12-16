# Changelog

All notable changes to this project are documented here.
The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and the project uses [Semantic Versioning](https://semver.org/).

## [Unreleased]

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

### Changed
- Secret scanning runs the gitleaks CLI over the full history instead of the
  gitleaks GitHub Action.
