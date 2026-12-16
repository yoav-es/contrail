# M5: live ingestion

How simulated aircraft get from a pure function into Postgres every 30
seconds, safely. Contract: `docs/specs/live-ingestion.md`, migration
`00003_live_schema.sql`, `/live/*` in `api/openapi.yaml`.

```
 cmd/poller (one process)
 ┌──────────────────────────────────────────────────────────────────────┐
 │ metrics :9092   advisory lock (dedicated conn)   retention goroutine │
 │                                                                      │
 │ loop: timer ─▶ source.Fetch(ctx, bbox) ─▶ writeSnapshot (1 tx) ─┐    │
 │         ▲                                                       │    │
 │         └──────────── NextDelay(outcome) ◀──────────────────────┘    │
 └──────────────────────────────────────────────────────────────────────┘
        │ poll_runs, aircraft (current state), positions (by day), NOTIFY
        ▼
 Postgres ──▶ api: /live/status (poll_runs), /live/aircraft (aircraft)
```

## 1. The source interface (`internal/live/source.go`)
```go
type PositionSource interface {
    Name() string
    Fetch(ctx context.Context, area BBox) (Snapshot, error)
}
```
- **Same idea as the connections `Engine` in M4:** the poller depends on the
  interface only. M6 adds OpenSky and adsb.lol as two more implementations,
  with no change to the loop.
- **Errors are values with types:**
  - `ErrRateLimited` is a *sentinel* (one fixed error value) that callers
    test with `errors.Is`.
  - `RateLimitError{RetryAfter}` is an error *type* that carries data, and
    callers extract it with `errors.As`.

  Together, a source can say "slow down, and here is by how much" through
  the ordinary `error` return.

## 2. The simulator (`internal/live/sim.go`, `geo.go`)
- **A pure function of (seed, time, routes).** No state changes between
  polls. The position at time *t* is computed from scratch, so a restart
  changes nothing and tests can ask for any moment.
- **Each aircraft's life is a chain of legs:** fly a real route along its
  great circle, park 40 min, pick the next route out of that airport
  deterministically (a hash of the seed, the aircraft and the leg number),
  and repeat.
  - Every chain starts at a fixed anchor date, with a per-aircraft offset,
    so the fleet doesn't depart all at once.
  - The first snapshot after a restart walks the chains forward from the
    anchor, which takes about 150 ms for 6,000 aircraft.
- **Physics:**
  - speed ramps 75 → 230 m/s over the first and last 30 km
  - altitude ramps to `min(11000 m, 30 m per km)` over the first and last
    200 km
  - heading is the great-circle bearing at the current point
- **icao24 addresses** come from a *bijection* (a one-to-one scramble) keyed
  by the seed, so 6,000 aircraft get 6,000 distinct addresses with no
  collision check.
- **`internal/clock`:** time is injected (`clock.Clock`, with a fake that
  you `Advance`). Tests can fast-forward hours in microseconds. This is the
  standard Go way to test time-dependent code: never call `time.Now()`
  directly in logic.

## 3. The poller loop (`internal/poller/poller.go`)
```go
timer := p.cfg.Clock.NewTimer(0)   // first poll immediately
defer timer.Stop()
for {
    select {
    case <-ctx.Done(): return nil  // SIGTERM: stop between polls
    case <-timer.C():
    }
    // (checks the advisory lock's connection is still alive; exits if not)
    r := p.Poll(ctx)               // fetch + write, with its own timeout
    timer.Reset(r.Delay)           // the next wait depends on this result
}
```
- **Why a `Timer` with `Reset`, not a `Ticker`:** a ticker fires at a fixed
  rate. Here every wait is chosen from the last outcome (success, error,
  rate limit, credits left), so the timer is re-armed each time.
- **`select` on `ctx.Done()`** is the cancellation idiom again. On shutdown
  the in-flight transaction is rolled back, because its context is
  cancelled, and the process exits in under 5 s.
- **Retention runs in its own goroutine** with an hourly timer, and stops
  through the same context.

## 4. Pacing (`internal/poller/pacing.go`)
`NextDelay(pacing, now, outcome, jitter)` is a **pure function**, with time
and randomness passed in, so 22 table-driven cases pin it exactly:

| Outcome | Delay |
|---|---|
| success | the interval (30 s), or, with credits (M6), what's left of the day ÷ the polls the credits still pay for |
| error #n | `interval × 2^(n-1)`, capped at 10 min, ±20% jitter |
| rate limited | `Retry-After` (jitter only adds), otherwise backoff with a 60 s floor |
| always | at least 1 s, so never a tight loop |

**Jitter** stops the "thundering herd": clients that fail together would
otherwise all retry at the same instant.

## 5. One instance: advisory lock (`internal/poller/lock.go`)
- `pg_try_advisory_lock(key)` is a lock on a number that only means
  something to us. Postgres releases it when the connection that took it
  closes, so a crashed poller can't leave a stale lock behind.
- **The connection must stay the same:** the lock belongs to one session.
  So it uses its own `pgx.Conn` and not the pool, which hands out a
  different connection each time.
- **A second poller** logs "another poller holds the lock", retries every
  10 s, and serves `/metrics` with `lock_held 0`. If the lock connection
  dies, `Run` exits 1 on purpose and Compose's `restart: unless-stopped`
  brings it back to take the lock again.

## 6. Writing a snapshot (`internal/poller/write.go`), one transaction
1. **Insert the `poll_runs` row** and get its id.
2. **COPY the states into a temporary staging table** (`ON COMMIT DROP`).
   COPY is the fastest bulk path, but it can't skip duplicates.
3. **`INSERT INTO positions SELECT ... ON CONFLICT DO NOTHING`** skips
   reports already stored.
4. **Upsert `aircraft`** from `DISTINCT ON (icao24)`, with
   `WHERE aircraft.last_seen < EXCLUDED.last_seen`, so an older report never
   overwrites a newer one.
5. **Set `aircraft_count`** to the rows actually inserted.
6. **`pg_notify('positions', id)`.** The notification is delivered only at
   commit, so a listener never hears about data it can't see yet.

## 7. Partitions and retention (`internal/poller/retention.go`)
- `positions` is `PARTITION BY RANGE (observed_at)`. The poller creates
  `positions_YYYYMMDD` for today and tomorrow, and drops partitions whose
  end is older than 48 h.
- A row for a day without a partition is **rejected by Postgres** ("no
  partition found for row"). The poller drops such states and counts them
  (`states_dropped_total{reason="no_partition"}`).
- **Dropping a partition is instant**, unlike `DELETE`, which also leaves
  dead rows for VACUUM. Queries on recent data only touch the newest
  partitions (*partition pruning*).

## 8. The two endpoints (`internal/live/service.go`, `httpapi/handlers_live.go`)
- **`/live/aircraft`** reads the **current-state table** `aircraft`, with a
  GiST index on `location`, not the history.
  - On 6,000 rows: Europe box 0.46 ms, a small box 0.03 ms, the whole
    world 3–5 ms.
  - A geography box has great-circle edges, so the index condition uses a
    slightly larger box, and the exact inclusive test runs on the
    coordinates.
- **`/live/status`** reads only `poll_runs`.
- **Not cacheable:** both are registered outside the ETag middleware and
  send `Cache-Control: no-store`. The data-version ETag only changes on
  imports, so it would serve stale positions.
- **A Go gotcha found in integration:** `r.URL.Query()` **silently drops**
  pairs containing `;` (since Go 1.17). So `?bbox=1;2;3;4` looked like "no
  bbox". `serve` now rejects any query string that `url.ParseQuery` can't
  parse cleanly, with a 400, for every endpoint.

## 9. Running it
```sh
docker compose up -d                       # poller starts with the stack
curl localhost:8080/api/v1/live/status
curl 'localhost:8080/api/v1/live/aircraft?bbox=33,29,36,34'   # over Israel
docker compose --profile observability up -d   # Grafana: "Contrail · Live ingestion"
```
