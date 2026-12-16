# M5 report: live ingestion

**Built by:**
- **Builder agent:** the source contract, the simulator, the poller (lock,
  pacing, writes, retention, metrics) and the `/live/*` endpoints.
- **Tester agent:** black-box e2e tests, written from the spec only.
- **Lead:** the contract, Compose, Prometheus, the dashboard, the load-test
  mix, integration, the docs and this report.

**Branch:** `feat/m5`. **Module doc:** [M5-live-ingestion.md](../modules/M5-live-ingestion.md)

## What was done
- **The `PositionSource` interface and the `replay` source:** deterministic
  simulated traffic on the real route network (great circles, climb and
  descent, 40 min turnarounds, real airline callsigns). `opensky` and
  `adsblol` fail at startup until M6.
- **The poller (`cmd/poller`)**, always on in Compose:
  - a single instance, enforced by an advisory lock
  - the adaptive timer loop
  - one write transaction per poll: COPY into staging, `ON CONFLICT DO
    NOTHING`, the current-state upsert, `pg_notify`
  - failure rows in the poll log
  - pacing with backoff, jitter, Retry-After and credits (credits from M6)
- **Retention:** daily `positions` partitions created ahead of time, dropped
  after 48 h, and old poll runs and aircraft removed.
- **API:**
  - `/live/status`: live, delayed, down or no data, plus "simulated"
  - `/live/aircraft?bbox=`: from the current-state table

  Both are excluded from ETags (`no-store`).
- **Observability:** 10 poller metrics, the Prometheus `poller` job, and a
  "Contrail · Live ingestion" dashboard.
- **Load test:** `/live/aircraft` is in the k6 mix (10%).

## Verified
| Check | Result |
|---|---|
| `go test ./...` | 16 packages pass, including the e2e suite: ingestion, single instance, determinism, retention, `/live/*` and the poller metrics |
| gofmt, vet, golangci-lint, `sqlc diff` | Clean (after the fixes below) |
| Real stack | The poller took the lock and created today's and tomorrow's partitions. The first poll stored **2,135 aircraft** over Europe and the Middle East, state `live`, staleness under 30 s. |
| Plausibility | Over Israel: El Al and Royal Jordanian flights at 11,000 m and 230 m/s, one descending through 6,558 m, two parked at Ben Gurion (on the ground, speed 0) |
| `/live/aircraft` on the real data | Whole world 10 ms end to end. The builder's EXPLAIN: Europe box 0.46 ms, a small box 0.03 ms (GiST index), whole world 3–5 ms. The target was 20 ms. |
| Prometheus and Grafana | The `poller` target is up, and the dashboard shows staleness, aircraft and rows written |

## Problems and solutions
| Problem | Solution |
|---|---|
| **A Go gotcha:** `r.URL.Query()` silently drops pairs containing `;` (Go 1.17+), so `?bbox=1;2;3;4` acted like "no bbox" and returned 200. The tester's test caught it. | `serve` now rejects any query string that `url.ParseQuery` can't parse, with a 400. That covers every endpoint, which all had the same hole (`/airports?limit=0;x` used to silently lose `limit`). Unit test added. |
| `errcheck` lint on the test harness (the error of a killed process wasn't used) | Discarded explicitly, with a comment |
| The tester found 14 ambiguities in the spec (for example, whether `/metrics` runs while waiting for the lock, which timestamps staleness uses, jitter on success) | Decided and sent to the builder mid-build. Recorded below. |
| Prometheus loads its config only at startup, so the new `poller` job wasn't scraped | Restarted Prometheus; Grafana too, for the new dashboard |
| **The storage estimate was about 2× low.** Measured at about 200 bytes per `positions` row, indexes included. | See open item 1 |

## Clarifications decided during the build
1. The poller reads `DATABASE_URL` and `LOG_LEVEL`. It serves `/metrics`
   before waiting for the lock, with `lock_held 0`.
2. `/live/status`:
   - With no rows: `source` null, `simulated` false.
   - With rows but no success: `down`, with null success fields.
   - Timestamps use `finished_at`.
3. Jitter only on error and rate-limit backoff. A success waits exactly the
   interval.
4. `credits_remaining` is absent for replay. Each poll's `aircraft_count`
   is the positions rows actually written.
5. `bbox` must be 4 finite numbers. `max_age_s` and `limit` must be
   integers.
6. **Simulator details:** for short hops the ramps take half the distance at
   most. The "+10 min" covers taxiing (on the ground) and the slow phases.
   Chains start from a fixed anchor date, 2026-01-01.

## Changes from the plan
- **The read endpoints moved from M7 into M5,** so ingestion can be checked
  from outside.
- **A current-state `aircraft` table** serves "where are the planes now";
  `positions` keeps the history.
- **Simulated replay instead of recordings.** Recorded replay is noted for
  after M6, local only.
- **Retention is 48 h** (it was 7 days).

## Agents and cost
| Agent | Tokens | Time |
|---|---|---|
| builder | ~251k | 21 min |
| tester | ~130k | 9 min |
| **Total** | **~381k** | (estimate was 250–350k) |

Over the estimate by about 10%: the builder's test coverage (22 pacing
cases, retention, a fake clock) was larger than planned.

## Open items
1. **Disk use:** at 30 s polls, `positions` grows about 1–1.2 GB a day, and
   48 h retention keeps 2.3–3.5 GB. Partitions are whole days and a day is
   dropped only when all of it is past 48 h, so up to nearly 3 days sit on
   disk just before a drop. (Measured on a small table; the per-row figure
   may shift at scale.)
   - **The levers:** `LIVE_POLL_INTERVAL=60s` halves it, or a smaller
     `LIVE_BBOX` or `LIVE_SIM_AIRCRAFT`. Hourly partitions would cut the
     peak to just over 2 days; that's a design change, left open.
   - **The defaults stay** until you decide. The spec's sizing note is
     corrected.
2. **Graceful shutdown on Linux** (SIGTERM) isn't covered by the e2e tests,
   because Windows has no SIGTERM. The unit tests cover context
   cancellation, and CI runs on Linux.
3. **M6:** the OpenSky (OAuth2) and adsb.lol clients, the credit-header
   pacing, and the privacy opt-out filtering before storing.
