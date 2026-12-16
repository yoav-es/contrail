# M0b: Contracts

**Goal:** fix the agreements that the wave-1 agents build against. The agents
work in parallel and can't see each other's code, so they have to share these
up front.

Reading time: about 20 minutes.

```mermaid
flowchart LR
    S["Schema<br/>00002_static_schema.sql"] --> IMP["M1 importer agent<br/>writes rows"]
    S --> API["M2 API agent<br/>reads rows"]
    F["Fixture<br/>static_small.sql"] --> API
    F --> T[tester agent]
    O["OpenAPI<br/>api/openapi.yaml"] --> API
    O --> WEB["M3 web agent<br/>generated TS types"]
    O --> T
```

| Contract | Shared by | File |
|---|---|---|
| Database schema | importer (writes), API (reads) | [00002_static_schema.sql](../../backend/internal/migrations/00002_static_schema.sql) |
| Test dataset | API, tester | [static_small.sql](../../backend/internal/testdb/fixtures/static_small.sql) |
| HTTP API | API (implements), web (calls), tester (checks) | [api/openapi.yaml](../../api/openapi.yaml) |

---

## 1. The schema (migration 00002)

| Table | Source | Notes |
|---|---|---|
| `countries` | OurAirports | ISO code as the primary key |
| `airports` | OurAirports | `location geography(Point,4326)`, plus a GiST index for spatial lookups |
| `airlines` | OpenFlights | IATA codes are **not unique** (airlines reuse them), so the API uses the numeric `id` |
| `aircraft_types` | OpenFlights | `routes.equipment` refers to these by IATA code |
| `routes` | OpenFlights | `distance_km` is computed by PostGIS on import |
| `import_runs`, `import_issues` | importer | What was loaded, and what was rejected and why |

Design points:
- **`geography`, not `geometry`.** `geography` measures on the round Earth, in metres. `ST_Distance` and `ST_DWithin` then give real kilometres with no projection maths.
- **Trigram (`pg_trgm`) GIN indexes** on names. A trigram index splits text into 3-letter pieces, so `"ben gurian"` still finds "Ben Gurion".
- **A partial unique index** on `airports.iata WHERE iata IS NOT NULL`: most small airfields have no IATA code, but the ones that do must be unique.
- **Constraints in the database:** `CHECK` and `REFERENCES` constraints mean bad data can't get in, even if the importer has a bug.

## 2. The fixture (test data)

- **What it is:** 10 real airports (TLV, ETM, LHR, LGW, CDG, FRA, JFK, DXB, IST and Herzliya, which has no IATA code), 6 airlines and 28 routes.
- **Deliberate edge cases:**
  - an inactive airline
  - an airline with no country
  - a codeshare route
  - a one-stop route
  - a route that only goes one way
  - ETM→JFK: no direct route, but it connects via TLV, for M4
- **How tests use it:**
  ```go
  pool := testdb.Start(t, testdb.WithFixture("static_small"))
  ```
  This starts a real PostGIS in Docker, applies every migration and loads the rows.

## 3. The API contract (OpenAPI)

| Endpoint | Returns |
|---|---|
| `GET /countries` | All countries |
| `GET /airports?q=&country=&type=&has_routes=&limit=&cursor=` | A page of airports |
| `GET /airports/nearby?lat=&lon=&radius_km=` | Nearest first, with `distance_km` |
| `GET /airports/{code}` | Detail plus stats; `code` is IATA or ICAO |
| `GET /airports/{code}/routes?direction=out\|in` | One entry per destination, listing its airlines |
| `GET /airlines?q=&country=&active=&limit=&cursor=` | A page of airlines |
| `GET /airlines/{id}` | Detail plus stats |
| `GET /airlines/{id}/routes` | The airline's network |

Conventions:
- **Cursor pagination:** each page returns `next_cursor`, and you pass it back to get the next page. Unlike `?page=3`, a cursor doesn't skip or repeat rows when data changes between requests.
- **Errors use one shape everywhere:** `application/problem+json` (RFC 9457).
- **Nullable fields** are written as `type: [string, "null"]`. They become `string | null` in TypeScript and `*string` in Go.
- **`security: []`:** the API is public and read-only, and the spec says so explicitly.

## 4. Generated code: two generators, one source of truth

- **sqlc (Go):** reads the migrations and `internal/store/queries/*.sql`, and generates typed Go functions. It runs from Docker, because its parser needs a C compiler on Windows.
  ```sh
  cd backend && docker run --rm -v "$(pwd -W):/src" -w /src sqlc/sqlc:1.31.1 generate
  ```
- **openapi-typescript (web):** reads `openapi.yaml` and writes `web/src/api/schema.d.ts`. `openapi-fetch` then checks every call at compile time:
  ```ts
  const { data } = await api.GET('/airports/{code}', { params: { path: { code: 'TLV' } } })
  //      ^ typed as Airport
  ```
- **CI's `contracts` job** fails if the spec doesn't lint, or if either generated file is out of date. Nobody can change a contract silently.

## 5. Go idioms in this module

- **Functional options:** `testdb.Start(t, testdb.WithFixture("x"))`.
  - `Option` is just `func(*options)`. Each option modifies the configuration, and `Start` applies them in order.
  - You get optional, named arguments without a big config struct. The pattern is common in Go libraries (Testcontainers itself uses it).
- **`testing.TB` and `t.Helper()`:** the helper accepts tests *and* benchmarks. `t.Helper()` makes a failure report the caller's line instead of a line inside the helper.
- **`t.Cleanup`:** registers teardown steps (stop the container, close the pool), which run in reverse order when the test ends. It's tidier than chains of `defer`.
- **`//go:embed fixtures/*.sql`:** compiles the SQL files into the test binary, so there are no file paths to break.
- **External test package (`package testdb_test`):** the test sees only exported names, exactly as other packages do.

## Questions to test yourself
1. Why does the API take an airline `id` but an airport `code`?
2. What would go wrong with `?page=N` pagination while the importer is running?
3. Why is `distance_km` computed by PostGIS during import instead of by the API on every request?
