# M4 report: connections, stats, caching and observability

**Built by:**
- **Backend agent:** connections, stats, the data cache, ETags and metrics.
- **Web agent:** the Stats and Connections pages and the Explore overview.
- **Tester agent:** black-box e2e tests, written from the specs only.
- **Lead:** the contract, the observability stack, the load test,
  integration, the docs and this report.

**Branch:** `feat/m4-observability`. **Module doc:** [M4-connections-stats-observability.md](../modules/M4-connections-stats-observability.md)

## What was done
- **`/connections`:** paths with up to 2 stops, a detour cap and a
  same-airline option. Two engines (an in-memory graph with A\*-style
  pruning, and SQL) are proven identical by tests and benchmarked.
- **`/stats/*`:** top airports, the route distance histogram, country stats,
  and a network overview for the empty Explore globe.
- **Data snapshot cache:**
  - an immutable snapshot behind `atomic.Pointer`, built in one consistent
    transaction
  - rebuilt by a goroutine when a new import succeeds; the old snapshot is
    kept if a rebuild fails
- **HTTP caching:** `ETag`, `Cache-Control` and `304 Not Modified` on every
  data endpoint. The ETag is derived from the data version and the build id.
- **Metrics:** Prometheus metrics on an internal port (requests, latency,
  304s, cache, connections search, the DB pool, the Go runtime).
- **Observability profile in Compose:**
  - Prometheus, and Grafana with 5 provisioned dashboards generated as code
  - k6 for load tests, streaming its results into Prometheus over
    OpenTelemetry
- **Load test:** `loadtest/static.ts` in TypeScript, with baseline and
  stress scenarios.
- **Web:**
  - a Stats page with three Recharts charts (lazy-loaded, with accessible
    summaries and data tables)
  - a Connections page that draws the chosen path on the globe
  - network points on the Explore globe when nothing is selected
- **Hands-on task T1:** [ETag matching](../tasks/T1-etag-match.md), reserved
  for you. A placeholder is in place.

## Verified
| Check | Result |
|---|---|
| Backend `go test ./...` | 14 packages pass, including the e2e suite (connections on both engines, stats with the cache on and off, ETag/304, refresh after an import, metrics) |
| gofmt, `go vet`, golangci-lint, `sqlc diff` | Clean |
| Web lint, build, `npm test` | Pass, 85 tests (58 in M3) |
| Generated API types | Unchanged against the spec |
| Real data (65,726 routes) | Snapshot built in about 330 ms. 304 on a matching ETag, 404 still wins for a bad code. Sensible results, e.g. ATL busiest with 907 routes, median route 1,195 km. |
| Prometheus and Grafana | The API is scraped, all 5 dashboards show data, and the k6 results arrive over OTLP |
| Visual check of the new pages | **Open:** your check |

## Benchmark: connection engines (engine time only, real data)
| Pair | max_stops | memory | sql | Speed-up |
|---|---|---|---|---|
| LHR→SYD | 1 | 16 µs | 2.5 ms | ~150× |
| LHR→SYD | 2 | 1.1 ms | 9.5 ms | ~9× |
| JFK→BKK | 2 | 0.97 ms | 12.0 ms | ~12× |
| TLV→JFK | 2 | 0.65 ms | 10.3 ms | ~16× |
| LLHZ→JFK (no path) | 2 | 11 ns | 0.6 ms | n/a |

The memory engine pays for its speed on every data change: building the
graph takes 83 ms and about 57 MB. That happens once per import, so the
memory engine stays the default.

## Load test results
**Setup:**
- k6 2.4 and the whole stack ran on the same laptop, so absolute numbers
  are pessimistic. The comparisons are the result.
- Each virtual user (VU) loops: one weighted request, then 1 s of think
  time.
- **Baseline:** ramp to 50 VUs, hold for 2 minutes, about 7,000 requests
  per run.

**Run 1, baseline, cache on, memory engine:** 42.9 req/s, 0 failed checks.
Overall p95 16.3 ms.

| Endpoint | median | p95 | p99 |
|---|---|---|---|
| `/stats/*` | 0.41 ms | 0.93 ms | 1.16 ms |
| `/connections` | 1.45 ms | 2.83 ms | 3.96 ms |
| `/airports/{code}` | 1.02 ms | 1.86 ms | 2.33 ms |
| `/airports/{code}/routes` | 2.69 ms | 4.20 ms | 6.25 ms |
| `/airlines/{id}/routes` | 1.04 ms | 2.03 ms | 2.57 ms |
| `/airports?q` (fuzzy search) | 15.0 ms | **197 ms** | 205 ms |

**Run 2 against run 1: the cache, off and on.**

| `/stats/*` | median | p95 | p99 |
|---|---|---|---|
| cache off (SQL per request) | 19.7 ms | 34.2 ms | 36.8 ms |
| cache on (snapshot) | 0.41 ms | 0.93 ms | 1.16 ms |
| speed-up | **~48×** | **~37×** | ~32× |

The overall p95 doubled with the cache off (16.3 → 33.4 ms), although stats
are only 15% of the requests.

**Run 3 against run 1: connections on the SQL engine and the memory engine.**

| `/connections` (whole request) | median | p95 | p99 |
|---|---|---|---|
| sql | 5.19 ms | 13.6 ms | 17.9 ms |
| memory | 1.45 ms | 2.83 ms | 3.96 ms |
| speed-up | **~3.6×** | **~4.8×** | ~4.5× |

The speed-up per request (about 4×) is smaller than in the engine-only
benchmark (10–150×). A request also pays for HTTP, resolving the two airport
codes and JSON encoding, which both engines share.

**Run 4, stress (steps to 400 VUs over 5 minutes, cache on, memory):**
- 55,676 requests at an average of 185 req/s, with 0 failed checks.
- The overall p95 rose only from 16.3 to 20.5 ms, and p99 to 247 ms.
- `/airports?q` was the only endpoint that slowed visibly: p95 197 → 252 ms,
  max 443 ms. Every other endpoint stayed within its baseline p95.
- **No breaking point was found.** With 1 s think time, 400 VUs can produce
  at most about 400 req/s, and the API kept up. Finding the real ceiling
  needs a test without think time (an arrival-rate scenario), a possible
  follow-up.

**Conclusions:**
1. The snapshot cache is the biggest single win: stats are about 48×
   faster at the median.
2. The memory engine is the right default: about 4× per request, about 10×
   or more in the search itself.
3. **The bottleneck is fuzzy airport search** (trigram similarity on name
   and city), at p95 about 200 ms. It is the first thing to optimise; see
   the open items.

## Problems and solutions
| Problem | Solution |
|---|---|
| **The spec contradicted itself.** "Skip the handler on an ETag match" and "errors never return 304" clash, because the ETag is the same for every URL: a bad airport code with a matching ETag got 304, not 404. The tester's tests caught it. | Followed RFC 9110 §13.1: the handler always runs, and only a 200 becomes a 304 (its body is discarded). Recorded as clarification 1 in `stats-cache.md`. |
| A tester assertion put LLHZ last in a tie, but the spec's tie-break by ident puts it 9th of 10 | Fixed the test |
| k6 2.x deprecated its Prometheus remote-write output | Used k6's OpenTelemetry output and Prometheus's OTLP receiver; spec updated |
| **The first load-test comparison was invalid.** `docker compose run k6` also reconciles its dependency, so it recreated the API with the default settings and undid "cache off" and "SQL engine". Prometheus showed only the memory engine had been used. | Reran with `run --no-deps`. The script now records the API's settings around each run, and the README warns about it. |
| My dashboard guesses for the pool metric names didn't match the implementation | Regenerated the dashboards with the real names |
| Git Bash rewrites `/scripts/...` into a Windows path for `docker run` | `MSYS_NO_PATHCONV=1`, documented in the README |
| The haversine (sphere) distance can be longer than PostGIS's ellipsoid distance, which could prune valid paths | The memory engine uses 0.99 × haversine as its lower bound |

## Changes from the plan
- **Observability moved from M8 into M4,** at your request, as an opt-in
  Compose profile.
- **Added:** the in-process snapshot cache with ETags, the network overview
  endpoint, and the same-airline option.
- **k6 uses OpenTelemetry** instead of Prometheus remote write, because the
  latter is deprecated.
- **304 semantics follow RFC 9110** (errors win) instead of the first draft
  of the spec.

## Agents and cost
| Agent | Tokens | Time |
|---|---|---|
| backend | ~228k | 19 min |
| web | ~163k | 11 min |
| tester | ~131k | 8 min |
| **Total** | **~522k** | (estimate was 400–600k) |

## Open items
1. **Your visual check** of `/stats`, `/connections` and the Explore overview
   at http://localhost:3000. The web agent flagged possible overlap of the
   median and p90 labels on the histogram.
2. **Task T1** (ETag matching) whenever you like. The e2e test
   `TestHTTPCachingETagLists` is skipped until then.
3. **Airport search latency** (p95 about 200 ms). Options:
   - a prefix index for short queries
   - raising the trigram similarity threshold
   - caching popular queries

   A good first optimisation topic.
4. **Optional:** an arrival-rate stress test to find the real ceiling.
5. **Release v0.1.0** after this PR merges: a `chore(release): v0.1.0` PR,
   the CHANGELOG moved under the version, an annotated tag, and the release
   workflow (plan §10b).
