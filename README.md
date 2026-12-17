# Contrail

**Flight routes and live aircraft on an interactive 3D globe.** A Go backend
on PostgreSQL + PostGIS, a React + TypeScript frontend, and Docker Compose.

![Live aircraft over the Atlantic, inside a 2,000 km area](docs/images/live.png)

- **Explore the route network:** about 66,000 routes between 3,270
  airports (OpenFlights), drawn as arcs from any airport, with pages for
  49,000 airports (OurAirports) and 6,000 airlines.
- **Find connections:** paths with up to two stops between any two
  airports, with distances, detour factors and the airlines on each leg.
- **Stats:** the busiest airports and the route-distance distribution, as
  charts with data tables.
- **Live:** aircraft positions pushed to the browser over Server-Sent
  Events, drawn as plane silhouettes coloured by altitude, and moving
  smoothly between polls. Click the Earth to see everything within a radius.
  Simulated by default; real data from [adsb.lol](https://adsb.lol/) on
  request.

| Explore | Connections |
|---|---|
| ![Routes from Tel Aviv](docs/images/explore.png) | ![Paths from TLV to JFK](docs/images/connections.png) |
| **Live: one aircraft** | **Grafana: live ingestion** |
| ![An aircraft's details and track](docs/images/live-aircraft.png) | ![The live ingestion dashboard](docs/images/grafana-live.png) |
| **Airport** | **Stats** |
| ![Tel Aviv's airport page](docs/images/airport.png) | ![Network statistics](docs/images/stats.png) |

## Try it

Needs Docker with Compose.

```sh
cp .env.example .env              # set the passwords
docker compose up -d --build      # first start downloads and imports the datasets
```

- **App:** http://localhost:3000 (the Live page is at `/live`)
- **API:** http://localhost:8080/api/v1/healthz; the contract is
  [`api/openapi.yaml`](api/openapi.yaml)
- **Dashboards (optional):** `docker compose --profile observability up -d`,
  then Grafana at http://localhost:3001

Real live data instead of the simulator (adsb.lol serves a 250 nm circle):

```sh
LIVE_SOURCE=adsblol LIVE_BBOX=31.5,29.5,37.5,34.5 docker compose up -d --no-deps poller
```

**Share a demo link** (Windows PowerShell, with the app up):

```powershell
.\scripts\share.ps1
```

It prints a temporary `https://….trycloudflare.com` address (also on the
clipboard and as a QR code), through a Cloudflare quick tunnel with no
account needed. Anyone with the address can use the app until you press
Enter. Only the web app is reachable through it, with a request limit per
visitor; the address is new each time and works while this computer is on.

## How it's built

```mermaid
flowchart LR
    OA[OurAirports + OpenFlights] --> IMP[importer] --> DB[(PostgreSQL<br/>+ PostGIS)]
    SRC[adsb.lol / replay simulator] --> POL[poller] -- "write tx + pg_notify" --> DB
    DB -- "queries, LISTEN" --> API[api: REST + SSE hub]
    B[Browser] --> WEB[web: nginx] --> API
```

A **modular monolith split by workload**: one Go module and one database,
run as processes that each do one job. The api and the poller never call
each other; the poller commits each poll and signals the API with
`pg_notify`. Full picture: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

**Some of the decisions** (all 23, with alternatives and costs, in
[docs/DECISIONS.md](docs/DECISIONS.md)):

- **Go's standard library router, pgx and sqlc:** SQL stays SQL and is
  checked at build time; no ORM, no framework.
- **Spec-first API:** the web types are generated from `openapi.yaml`, and
  CI fails if the code drifts from the contract.
- **One database read per poll, a filter per client:** the stream hub
  holds an immutable *picture* (every aircraft's latest position, read
  once per poll) behind an `atomic.Pointer`, filters it in
  memory per client, and drops a client that falls behind instead of
  slowing everyone down.
- **SSE with whole snapshots:** plain HTTP through nginx, automatic
  reconnects, and a missed event loses nothing.
- **Collect everything, view a part:** the poller collects as wide as its
  source allows; each visitor picks a point and radius.
- **Privacy before storage:** aircraft in the FAA's PIA and LADD
  programmes (and a local opt-out list) are dropped before anything is
  written.
- **Licences respected:** OpenSky's terms require a written agreement for
  automated use, so its client is built and tested but not run.

## Quality

- **Tests at every level:** over 180 Go test functions (unit tests, integration
  tests on a real PostGIS via Testcontainers, and 30 end-to-end tests that
  run the real binaries) and 19 web test files (Vitest + Testing Library).
- **Tests from the spec:** each feature has a written spec, and its
  black-box e2e tests were written from that spec alone, without seeing
  the implementation (an independent tester per feature).
- **CI on every push and tag:** gitleaks, `go vet`, golangci-lint,
  `go test -race`, the web lint, typecheck, tests and build, contract
  checks (Redocly, generated types, `sqlc diff`), image builds and
  Conventional Commits.
- **Measured, not guessed:** broad airport searches went from ~200 ms to
  ~20 ms after a profiled change
  ([report](docs/reports/perf-airport-search.md)); k6 load tests stream
  into Grafana.
- **Observability:** Prometheus metrics on separate ports and six Grafana
  dashboards generated from code.

## Develop

```sh
# Backend (needs Go and Docker for the integration tests)
cd backend
go test -short ./...        # unit tests only
go test ./...               # + integration and e2e tests (Testcontainers)
# On Windows, set the Docker address first:
#   export DOCKER_HOST=npipe:////./pipe/docker_engine

# Regenerate code after changing the contract (CI checks both)
docker run --rm -v "$(pwd -W):/src" -w /src sqlc/sqlc:1.31.1 generate   # from backend/
npm run gen:api                                                       # from web/

# Web
cd web
npm install
npm run dev                 # http://localhost:5173, proxies /api to :8080
npm run dev:mock            # no backend needed: a mock API and a fake live fleet
```

**Load tests** (k6, TypeScript, results in Grafana):

```sh
docker compose --profile observability run --rm k6 run -o opentelemetry /scripts/static.ts
docker compose --profile observability run --rm k6 run -o opentelemetry -e SCENARIO=stress /scripts/static.ts
```

On Git Bash for Windows, prefix these with `MSYS_NO_PATHCONV=1`. To compare
API settings (e.g. `CACHE_ENABLED=false`), restart the api with them first
and add `--no-deps` to the k6 `run`.

**Screenshots:** `scripts/screenshots/run.sh` retakes the images above from
the running stack, in the Playwright Docker image (WebGL on the CPU).

**Linux note:** the poller runs as the distroless `nonroot` user, so with
`LIVE_RECORD=true` on Linux the `./data/live` folder must be writable by
uid 65532. Docker Desktop doesn't need this.

## Layout

| Path | What |
|---|---|
| `backend/` | Go module: `cmd/` (the binaries) and `internal/` (packages) |
| `web/` | React + TypeScript (Vite) |
| `api/openapi.yaml` | The API contract |
| `observability/` | Prometheus config, Grafana provisioning and dashboards |
| `loadtest/` | k6 load tests |
| `scripts/screenshots/` | The README screenshots, as code |
| `docs/ARCHITECTURE.md`, `docs/DECISIONS.md` | How it fits together, and why |
| `docs/specs/` | The behaviour contracts the code and tests follow |
| `docs/modules/`, `docs/reports/` | An explainer and a report per milestone |
| `CONTRIBUTING.md` | Commit, PR and release rules |

## Data and attribution

- **Airports:** [OurAirports](https://ourairports.com/data/), public domain.
- **Airlines, routes, aircraft types:**
  [OpenFlights](https://openflights.org/data), ODbL. Routes are historical
  (~2014).
- **Live positions:** [adsb.lol](https://adsb.lol/), ODbL 1.0. The live
  layer defaults to a simulator (`LIVE_SOURCE=replay`), so nothing calls
  an external API unless you choose to.
- **The OpenSky Network:** a client is included and tested against fakes,
  but OpenSky's terms require a written agreement for any automated use of
  its REST API. Only run `LIVE_SOURCE=opensky` if you have one (see
  [docs/specs/live-sources.md](docs/specs/live-sources.md)).
- **Privacy:** aircraft in the FAA's PIA and LADD programmes are never
  stored.

## Licence

The code is under the [MIT licence](LICENSE). The datasets keep their own
licences, listed above.
