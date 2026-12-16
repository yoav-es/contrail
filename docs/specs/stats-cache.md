# Spec: stats endpoints and the data cache (M4)

`api/openapi.yaml` (`/stats/*`) defines the shapes. This file pins down the
**behaviour**. Examples use the `static_small` fixture; every number below
was checked with SQL against it.

## General (all `/stats/*`)
- Invalid parameter values give 400 (an unknown `by`, a `bucket_km` outside
  the enum, `limit` out of range).
- **Ties** are broken by the airport `ident` or the country `code`,
  ascending, so the order is deterministic.
- **Rows whose ranking measure is 0 are left out.** An airport with no
  routes is not a "top airport".
- Counts are integers. Distances are rounded to 1 decimal.

## `GET /stats/airports/top`
- `routes`, `destinations` and `airlines` mean the same as in
  `Airport.stats`: `routes_out`, distinct destination airports, and
  distinct airlines with a route leaving.
- All three values are returned; `by` picks the ordering (descending).
- **Fixture, `by=routes`** (9 airports, LLHZ left out):
  TLV 10, LHR 5, FRA 4, DXB 3, JFK 2, then LGW, CDG, ETM and IST with 1
  each (ident order: EGKK, LFPG, LLER, LTFM).
- **Fixture, `by=airlines`:** TLV 5; LHR 2, JFK 2; then FRA, LGW, CDG, ETM,
  IST, DXB with 1 each.
- **Fixture, `by=destinations`:** TLV 7; FRA 4, LHR 4 (EDDF before EGLL);
  DXB 3; JFK 2; LGW, CDG, ETM, IST 1.
- `limit=3&by=routes` gives TLV, LHR, FRA.

## `GET /stats/routes/distance-histogram`
- Counts **route rows** (not distinct airport pairs) by `distance_km`.
- **Bucket i** covers `[i × bucket_km, (i+1) × bucket_km)`.
- **Buckets are contiguous** from 0 up to the bucket that holds the
  longest route, **including empty buckets** (`routes: 0`). A chart can
  draw them directly.
- **`summary`:** `routes` (the total), `median_km` and `p90_km` (continuous
  percentiles, as PostgreSQL's `percentile_cont`), and `max_km`.
- **No routes at all:** `summary.routes = 0`, the three distances `null`,
  `items: []`.
- **Fixture, `bucket_km=500`:** 23 buckets, from `[0, 500)` to
  `[11000, 11500)`. Non-zero buckets:
  - 0: 4, 500: 1, 1000: 1, 1500: 1, 2000: 2, 2500: 3, 3000: 2, 3500: 5
  - 5500: 4, 6000: 1, 8000: 1, 9000: 2, 11000: 1

  The rest are 0. Summary: routes 28, median 3425.0, p90 8374.0, max 11021.8.

## `GET /stats/countries`
- **`airports`:** airports located in the country. **`routes`:** route rows
  whose origin airport is in the country. **`airlines`:** airlines whose
  `country_code` is the country (airlines with no country are not counted).
- **Fixture, `by=routes`:** IL 11, GB 6, DE 4, AE 3, US 2, FR 1, TR 1.
- **Fixture, `by=airports`:** IL 3, GB 2, then AE, DE, FR, TR, US with 1.
- **Fixture, `by=airlines`:** IL 2 (El Al and Sun d'Or; inactive airlines
  count), then AE, DE, GB with 1. US, FR and TR have 0 and are left out.

## `GET /stats/network`
- Airports with at least one route. `routes` = route rows leaving **plus**
  arriving. `destinations` = distinct airports it has a route to.
- Ordered by `routes` descending, then ident. Default `limit` 500.
- **Fixture:** TLV 18, LHR 10, JFK 7, FRA 6, DXB 5, CDG 3, ETM 3, IST 3,
  LGW 1 (9 airports; LLHZ left out).

## Data version, ETag and HTTP caching (all data endpoints)
- **Data version:** the highest `import_runs.id` with `status = 'succeeded'`,
  or 0 if there is none. It changes only when an import loads new data
  (a skipped run doesn't change it).
- **ETag:** `"d<data version>-<build>"`, e.g. `"d42-b1f3c9a"`. `<build>` is
  the API's build id (the git commit, injected at build time; `dev` when
  run with `go run`). It changes on upgrades, so a new API version with a
  different JSON shape never serves a 304 for an old body.
  - It is the same for every data endpoint and every query string. That is
    correct: browsers cache per URL, and the body for one URL changes only
    when the data or the build changes.
- **Every data endpoint** (everything except `/healthz` and `/readyz`, and
  including the existing M2 endpoints) sends on its 200 responses:
  - `ETag: <etag>`
  - `Cache-Control: public, max-age=300`
- **Conditional requests:** if the request's `If-None-Match` contains the
  current ETag (a single value, a comma-separated list, or `*`), the answer
  is **304** with the same two headers and **no body**, provided the
  request would otherwise have been a 200. Weak validators (`W/"..."`) match
  too (RFC 9110 weak comparison).
- **Errors (400/404) carry no ETag** and never return 304.

## The in-process cache
- **What it holds:** one immutable **snapshot**: the data version, the
  results the `/stats/*` endpoints need, and the in-memory connections
  graph (when `CONNECTIONS_ENGINE=memory`).
  - The stats are stored at their maximum `limit`, and requests slice them.
    The histogram is stored per allowed `bucket_km`.
- **Publishing:** the snapshot sits behind an `atomic.Pointer`. Readers load
  it with no lock. A rebuild creates a whole new snapshot and swaps it in
  with one atomic store, so a reader never sees a half-built one.
- **Startup:** the first snapshot is built before `/readyz` answers 200.
  Until then `/readyz` gives 503, and `/healthz` stays 200.
- **Refresh:** a background goroutine checks the data version every
  `CACHE_REFRESH_INTERVAL` (default `30s`). If it changed, it rebuilds and
  swaps. It stops when the server's context is cancelled (graceful shutdown).
- **A failed rebuild keeps the old snapshot**, logs an error, increments a
  metric, and retries on the next tick.
- **`CACHE_ENABLED=false`** (default `true`):
  - `/stats/*` run their SQL on every request.
  - The data-version check and ETags still work.
  - The memory connections engine still keeps its graph, which it needs
    to work at all.

  This switch exists for the load test's before/after comparison.
- **Observable test:** with the cache on, insert a new succeeded
  `import_runs` row plus extra routes. Within `CACHE_REFRESH_INTERVAL` (set
  short in tests), `/stats/network` shows the new numbers and the ETag
  changes.

## Clarifications (decided during integration)
1. **Errors win over a matching ETag.** The ETag is the same for every URL,
   so a request with bad parameters could carry a matching `If-None-Match`.
   RFC 9110 §13.1 says preconditions are ignored when the response would not
   be a 2xx. So the handler always runs, and only a 200 becomes a 304 (the
   body is discarded, not sent). This replaces an earlier line saying the
   handler's query is not run on a match.
2. **Before the first snapshot:** data endpoints send no ETag. `/stats/*`
   (with the cache on) and `/connections` on the memory engine answer
   `503` problem+json, "data is loading". `/readyz` is 503 until then, so
   Compose and load balancers don't route traffic there.
3. **ETag with `CACHE_ENABLED=false`:** the version still comes from the
   snapshot's refresher, so the ETag can lag a new import by up to one
   refresh interval.
4. **Metric `route` label:** the mux pattern without the method
   (`/api/v1/airports/{code}`). Unmatched paths, 405s and the catch-all
   become `unmatched`; unusual methods become `method="other"`.

