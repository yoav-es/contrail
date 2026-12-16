# Contrail

Flight routes on an interactive 3D globe, with tables and charts, backed by
PostgreSQL + PostGIS. Go backend, React + TypeScript frontend, Docker Compose.

> Status: early development (contracts for wave 1). See [docs/PLAN.md](docs/PLAN.md).

## Run it

```sh
cp .env.example .env        # then edit the values
docker compose up --build
```

- Web: http://localhost:3000
- API: http://localhost:8080/api/v1/healthz

## Develop

```sh
# Backend (needs Go and Docker for integration tests)
cd backend
go test -short ./...        # unit tests only
go test ./...               # + integration tests (starts PostGIS via Testcontainers)
# On Windows, set the Docker address first, or parallel container starts can fail:
#   export DOCKER_HOST=npipe:////./pipe/docker_engine

# Regenerate code after changing the contract (CI checks both are up to date)
docker run --rm -v "$(pwd -W):/src" -w /src sqlc/sqlc:1.31.1 generate   # from backend/
npm run gen:api                                                       # from web/

# Web
cd web
npm install
npm run dev                 # http://localhost:5173, proxies /api to :8080
```

## Layout

| Path | What |
|---|---|
| `backend/` | Go module: `cmd/` (binaries) and `internal/` (packages) |
| `web/` | React + TypeScript (Vite) |
| `api/openapi.yaml` | API contract |
| `docs/PLAN.md` | Architecture and milestones |
| `docs/modules/` | One short explainer per module |
| `CONTRIBUTING.md` | Commit, PR and release rules |

## Data and attribution

Planned sources: [OurAirports](https://ourairports.com/data/),
[OpenFlights](https://openflights.org/data) (ODbL), and live positions from
[The OpenSky Network](https://opensky-network.org/) and [adsb.lol](https://adsb.lol/).
Attribution details follow as each source is added.
