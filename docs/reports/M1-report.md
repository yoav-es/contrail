# M1 report: Static-data importer

**Built by:** the importer agent (code, unit and integration tests, Docker, the [module doc](../modules/M1-importer.md)) and the tester agent (black-box tests). Integrated by the lead.
**Branch:** `feat/m1-importer`
**Wave 1 cost:** about 690k tokens for all four agents; the estimate was 1–1.5M.

## What was done
- **`cmd/importer`:**
  - `-data-dir` and `-offline` flags
  - JSON logs on stderr, one summary line per source on stdout
- **`internal/importer`:**
  - a streaming CSV reader that keeps each raw line
  - each cleaning, matching and dedupe rule as a pure function
  - SHA-256 checksums, and a skip when nothing changed
  - one transaction that empties and reloads the tables, with pgx `CopyFrom` into TEMP staging tables
  - PostGIS computes the points and `distance_km`
  - `import_runs` rows are written outside the data transaction, so a failure still leaves a `failed` record
- **Docker:**
  - `/importer` added to the image, with a `/data` directory owned by nonroot
  - an `importer` service in Compose with its own volume; the api doesn't wait for it
- **Black-box tests** (`backend/test/e2e`):
  - they run the real importer binary on hand-crafted input files
  - every rule in the spec, plus: the skip run, a full replace, a missing file, a database error with rollback, and a missing `DATABASE_URL`

## Verified
| Check | Result |
|---|---|
| gofmt, vet, golangci-lint | Clean |
| Importer unit and integration tests | 22 tests (107 counting subtests), all pass |
| Black-box importer tests | 15 rule checks and 5 scenarios, all pass against the real binary |
| Real data in Docker Compose | Loads in about 5 s. A second run is skipped. |

| Source | Loaded | Rejected |
|---|---:|---:|
| ourairports/countries.csv | 249 | 0 |
| ourairports/airports.csv | 49,344 | 0 |
| openflights/airlines.dat | 6,161 | 0 |
| openflights/routes.dat | 65,726 | 1,937 |
| openflights/planes.dat | 246 | 0 |

**Where the 1,937 rejected routes come from:**
- **1,457 `unmatched_airport`:** OpenFlights airport codes that OurAirports doesn't have anymore, or never had.
- **479 `unmatched_airline`:** routes with no airline id whose airline code doesn't exist in `airlines.dat`.
- **1 `same_airport`.**

There were also 239 airlines with an unmappable country name (loaded with `country_code = NULL`) and 14 duplicate aircraft IATA codes.

## Problems and solutions
| Problem | Solution |
|---|---|
| The tester's rollback test caused its database error with an invalid continent, assuming "every row becomes a country". The importer validates continents itself and rejects such a row, so no error happened. | The importer's behaviour is the better one, so it's now in the spec (clarification 2). The test now causes a **real** database error with a trigger that refuses inserts into `routes`. It's still black-box: it changes only the database. |
| The spec left several things open (see the list below) | Decided and added to `docs/specs/importer.md` → "Clarifications". The importer and the tests already agreed on all of them. |
| Splitting the tester's work into per-milestone PRs broke the build: the importer tests used two helpers from the API test files, and three API-only harness helpers became unused | Moved `str` and `equalStrings` into the shared `helpers_test.go`. The API harness (`startAPI` etc.) moves to the M2 PR. |
| The importer agent's file writer twice put a literal byte-order mark (an invisible character) where it meant to write the escape `﻿`, and Go refused to compile it | The agent fixed it by replacing those bytes. |

## Changes from the plan
- **The importer's rules are specified in detail** (`docs/specs/importer.md`), including 12 clarifications decided during integration.
- **A full reload in one transaction,** not a row-by-row update. It's simpler, and readers never see half an import.
- **The api doesn't depend on the importer** in Compose. It starts even when offline, serving the previous data or none.
- `.claude/worktrees/` is git-ignored; the agents' worktrees live there.

## Open items
- **Open:** none.
- M2 (API) and M3 (web) follow as separate PRs.
