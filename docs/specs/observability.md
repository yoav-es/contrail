# Spec: metrics, Prometheus, Grafana and the load test (M4)

## Metrics endpoint
- **The API serves Prometheus metrics at `GET /metrics` on a separate
  listener,** `METRICS_ADDR` (default `:9091`).
  - It is **not** on the public port and not proxied by nginx, so the
    internet never sees internals. Only Prometheus, inside the Compose
    network, scrapes it.
  - `METRICS_ADDR=""` turns the listener off.
- **Library:** `github.com/prometheus/client_golang`, with its own registry
  (not the global default), so tests can create fresh ones.
- It is not part of `api/openapi.yaml`, which describes the public API only.

## Metrics
All names are prefixed `contrail_`. Label values must come from a **small,
fixed set**: never raw paths, codes or query strings (each distinct label
value creates a new time series, and unbounded labels can exhaust
Prometheus's memory).

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `contrail_http_requests_total` | counter | `route`, `method`, `code` | Requests handled. `route` is the mux pattern (`/api/v1/airports/{code}`), never the raw path. Unmatched paths use `route="unmatched"`. |
| `contrail_http_request_duration_seconds` | histogram | `route`, `method` | Latency. Buckets: 1 ms to 5 s (e.g. .001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5). |
| `contrail_http_requests_in_flight` | gauge | | Requests being handled now. |
| `contrail_cache_data_version` | gauge | | Data version of the current snapshot. |
| `contrail_cache_snapshot_age_seconds` | gauge | | Seconds since the current snapshot was built. |
| `contrail_cache_rebuilds_total` | counter | `result` (`ok`, `error`) | Snapshot builds. |
| `contrail_cache_rebuild_duration_seconds` | histogram | | How long a build takes. |
| `contrail_http_not_modified_total` | counter | `route` | 304 responses (ETag hits). |
| `contrail_connections_search_duration_seconds` | histogram | `engine` (`memory`, `sql`) | Time inside the search itself. |
| `contrail_db_pool_*` | gauges/counters | | From `pgxpool.Stat()`: acquired, idle and total connections, max size, acquire count, total acquire wait time, empty acquires (a request had to wait for a connection). |

The Go runtime and process collectors (goroutines, GC, memory, CPU) are
registered too.

## Compose profile `observability`
- **Start:** `docker compose --profile observability up -d`. Without the
  profile, nothing below starts, so the normal stack stays light.
- **`prometheus`** (`prom/prometheus`, pinned version):
  - scrapes `api:9091` every 5 s; config in `observability/prometheus.yml`
  - retention 7 days, kept in a named volume
  - runs with `--web.enable-otlp-receiver`, so k6 can push results over
    OpenTelemetry (OTLP). k6 2.x deprecated its Prometheus remote-write
    output in favour of OpenTelemetry, so the contract uses OTLP.
  - port 9090 bound to `127.0.0.1` only
- **`grafana`** (`grafana/grafana`, pinned version):
  - port 3001 bound to `127.0.0.1`
  - admin password from `.env` (`GRAFANA_ADMIN_PASSWORD`, with a
    placeholder in `.env.example`)
  - anonymous read-only viewing enabled for local use
- **Provisioning as code:** the Prometheus datasource and the dashboards are
  provisioned from `observability/grafana/`, as JSON committed to the repo.
  `docker compose up` shows them ready-made, with no clicking.

## Dashboards
1. **API overview:**
   - requests per second by route
   - p50/p95/p99 latency by route, from histogram quantiles
   - error rate (5xx and 4xx separately)
   - share of 304s
   - requests in flight
2. **Data and cache:**
   - data version
   - snapshot age
   - rebuilds and their duration
   - connections search time per engine
3. **Database pool:**
   - acquired, idle and total connections
   - acquire wait time
   - empty acquires
4. **Go runtime:** goroutines, heap, GC pauses, CPU.
5. **Load test (k6):**
   - virtual users
   - k6's request rate, latency percentiles and failed-check rate, pushed
     by k6's OpenTelemetry output into Prometheus's OTLP receiver
   - shown next to the API's own latency, to tell client-side from
     server-side time

## Load test
- **Script:** `loadtest/static.ts` (TypeScript; k6 2.x runs it directly).
  Helpers are typed, and the base URL comes from `__ENV.BASE_URL` (default
  `http://api:8080/api/v1`).
- **Run:** in Docker on the Compose network, e.g.
  `docker compose --profile observability run --rm k6 run -o opentelemetry /scripts/static.ts`.
  The `k6` service sits in the `observability` profile, and with `-o opentelemetry` results
  stream to Prometheus.
- **Mix per iteration** (a weighted random choice, then a 1 s think time):
  - 25%: airport routes for a random hub
  - 15%: airport search (`q` from a fixed word list)
  - 10%: airport detail
  - 10%: an airline's routes
  - 15%: `/stats/*` (one of the four)
  - 15%: `/connections` between random hub pairs (`max_stops` 1 or 2)
  - 10%: `/live/aircraft` for one of four map views (added in M5)
- **Scenarios** (k6 `stages`):
  - **baseline:** ramp to 50 VUs and hold
  - **stress:** step up to 400 VUs until p95 > 500 ms or errors > 1%
- **Thresholds:** `http_req_failed rate < 1%`, `p(95) < 300 ms` for the
  baseline.
- **Runs for the M4 report:**
  - baseline with `CACHE_ENABLED=false` against `true`
  - `CONNECTIONS_ENGINE=sql` against `memory`
  - the stress run

  Record requests per second, p50/p95/p99 and errors, plus a Grafana
  screenshot of each.
- **Not run on every PR.** Shared CI runners give noisy numbers, so CI has
  no load-test job in M4.
- **Caveat for the report:** k6 and the stack share one laptop, so absolute
  numbers are pessimistic. The comparisons are the result.
