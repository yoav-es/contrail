# M2 report: Static read API

**Built by:** the API agent (queries, services, handlers, tests, the [module doc](../modules/M2-api.md)) and the tester agent (black-box API tests). Integrated by the lead.
**Branch:** `feat/m2-api`

## What was done
- **SQL** in `internal/store/queries/` (airports, airlines, countries), generated into typed Go with sqlc.
  - **Search:** the trigram `%` operator, plus an escaped `ILIKE`.
  - **Nearby:** `ST_DWithin`.
  - **Pagination:** keyset with row comparison, fetching one extra row to know whether another page exists.
- **Packages:**
  - `cursor`: opaque, checksummed cursors. A tampered or wrong-list cursor gives 400.
  - `model`: response structs. Nullables are always present, lists are never `null`, and numbers are rounded.
  - `countries`, `airports`, `airlines`: thin services, each with a small `Store` interface.
  - `httpapi`: parameter parsing, handlers, and one function that maps errors to status codes.
  - `app`: the wiring.
- **All 8 static endpoints** from `api/openapi.yaml`. `cmd/api` still needs only `DATABASE_URL`, `HTTP_ADDR` and `LOG_LEVEL`.
- **Black-box tests** (`backend/test/e2e`): run the real `api` binary on the fixture and check every endpoint and spec rule. Every 200 response is validated against the OpenAPI schema with a JSON-Schema validator.

## Verified
| Check | Result |
|---|---|
| gofmt, vet, golangci-lint, `sqlc diff` | Clean |
| API unit and integration tests | 293 pass. Every fixture example in the spec is covered, and pagination returns every row exactly once over 10 filter sets × several page sizes. |
| Black-box API tests | About 160 endpoint checks and about 75 rule checks (400s, 404s, limits, tampered cursors, formats), all pass against the real binary, with every body validated against `openapi.yaml` |

**Speed on the real data** (49k airports, 66k routes; the second of two requests, on a laptop):

| Endpoint | Time |
|---|---:|
| `/airports/TLV`, `/countries`, `/airports/nearby` | 5–11 ms |
| `/airports/ATL/routes` (the biggest hub) | 23 ms |
| `/airports?limit=50`, browse ordered by type and name | 32 ms |
| `/airlines?limit=50`, ordered by route count | 64 ms |
| `/airports?q=london`, fuzzy search | 129 ms |

## Problems and solutions
| Problem | Solution |
|---|---|
| sqlc dropped a parameter written as `-@after_routes` | The query computes `neg_routes`, and the cursor stores that (agent) |
| sqlc typed `sqlc.narg(..)::bpchar` as `interface{}` | Write `CAST(sqlc.narg('country')::text AS bpchar)`. This gives `pgtype.Text` and keeps the `char(2)` index usable (agent) |
| `testdb.Start` ties its container to the test that calls it, so sharing one through `sync.Once` stopped it after the first test | One parent test with subtests (agent) |
| Gaps in the spec: malformed codes, empty `q`, boolean values, unknown paths, search ties, cross-list cursors | Decided as the API already behaves. Added to `docs/specs/api-static.md` → "Clarifications", **with black-box tests added** for the ones the tester had left untested |
| The tester's API harness had been held back from the M1 PR | It's added here as `apiharness_test.go`, and the shared helpers are deduplicated |

## Changes from the plan
- **The package layout is finer than the plan's:** `store`, `model`, `cursor`, `app`, and one service per area. Routes live inside `airports` and `airlines`. The plan (§3) is updated.
- **An unknown path returns a problem+json 404** instead of Go's plain-text one.

## Decisions
- **No extra index for the list orderings for now.** The API agent pointed out that browse lists sort the whole filtered set on each page. On the real data the slowest browse takes 64 ms, so an index would add complexity without a visible gain. If it becomes a problem later, an expression index would mean a new migration.
- **Fuzzy search (~130 ms) is the slowest endpoint.** It's acceptable for now, and the trigram indexes are already there.
