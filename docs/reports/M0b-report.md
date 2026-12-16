# M0b report: Contracts (wave 0, part 2)

**Branch:** `feat/contracts`
**Built by:** the lead alone, no agents
**Status:** done locally; PR next

## What was done
- **Schema:** migration `00002_static_schema.sql` adds countries, airports (PostGIS `geography`, GiST and trigram indexes), airlines, aircraft types, routes, and the import bookkeeping tables `import_runs` and `import_issues`.
- **Test data:**
  - `internal/testdb` starts a migrated PostGIS for any test.
  - The `static_small` fixture holds 10 airports, 6 airlines and 28 routes, with edge cases.
  - A test checks the fixture's row counts and a PostGIS distance.
- **sqlc:** `sqlc.yaml` and the `internal/store` package, generated from the migrations plus `queries/*.sql`, pinned to 1.31.1 and run from Docker.
- **API contract:** the full `api/openapi.yaml` for the wave-1 static endpoints, linted with Redocly (`redocly.yaml`).
- **Web:**
  - TypeScript types generated from the spec (`npm run gen:api`).
  - A typed `openapi-fetch` client.
  - The placeholder page now uses that client.
- **CI:** a new `contracts` job lints the spec and fails if the generated TS types or sqlc code are out of date. The `images` job now waits for it.
- **Licenses confirmed** on the sources' own sites: OurAirports is public domain; OpenFlights is ODbL with a free-license requirement for public derived databases.

## Verified
| Check | Result |
|---|---|
| gofmt, go vet, golangci-lint | Clean, 0 issues |
| All Go tests, including the Docker integration tests | Pass; 5/5 repeated runs pass with `DOCKER_HOST` set (see problems) |
| Fixture: row counts, TLV–LHR ≈ 3,590 km | Pass |
| `sqlc diff` | Clean |
| `redocly lint` | Valid, no warnings |
| Web lint and build (typechecks against the generated types) | Pass |

## Problems and solutions
| Problem | Solution |
|---|---|
| The session restarted mid-task and the OpenAPI lint was cut off | Re-ran it. The work in progress was intact. |
| Redocly flagged `security-defined` 10 times | The API is deliberately public and read-only, so I declared `security: []` at the root (no authentication, stated explicitly). |
| Redocly wants a 4xx response on every operation | `healthz`, `readyz` and `countries` take no input, so I turned the rule off in `redocly.yaml`, with the reason written next to it. |
| `openapi-typescript` requires TypeScript 5; the project uses TypeScript 7 | It's only needed while generating, so I run it in isolation via `npx` with a pinned version. Its output is a plain `.d.ts` file that TypeScript 7 checks without issue. |
| sqlc's Postgres parser needs a C compiler on Windows | Run sqlc from its Docker image locally; CI uses `setup-sqlc`. Both are pinned to 1.31.1. |
| **Flaky local tests:** when two packages start containers at the same moment, Testcontainers' Docker detection on Windows fails ("rootless Docker is not supported on Windows") | Set `DOCKER_HOST=npipe:////./pipe/docker_engine` when running tests on Windows. It's documented in the README and will go into every agent's instructions. CI (Linux) is not affected. |

## Changes from the plan
- **`routes.path` dropped.** react-globe.gl draws arcs from the two endpoints, so a stored line added nothing. `distance_km` is still computed in PostGIS.
- **Airlines are addressed by numeric `id`, not `{code}`,** because airline IATA codes are reused.
- **Added:**
  - `GET /countries`, for the filter dropdowns.
  - `direction=out|in` on airport routes.
  - `has_routes` on airport search.
- **Airport routes are grouped per destination,** listing every airline on that pair. That gives one arc per pair on the globe, instead of a separate route row per airline.
- **Airport import scope:** large, medium and small airports and seaplane bases. Heliports, balloon ports and closed airports are excluded, enforced by a `CHECK` constraint.
- **Contracts are written per wave:** `/connections` and `/stats/*` will be specified in the wave-2 contract, before M4.
- **Shared tooling the plan didn't name:** the `testdb` helper, the fixture, Redocly, openapi-typescript and openapi-fetch.

## Open items / next
1. Your OK to commit, push and open the contracts PR. Then I check CI and merge.
2. **Wave 1:** the importer, API, web and tester agents in parallel. I'll send you the cost estimate before launching them.
