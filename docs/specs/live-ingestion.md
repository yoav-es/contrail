# Spec: live ingestion (M5)

The schema is migration `00003_live_schema.sql`. The API shapes are
`/live/status` and `/live/aircraft` in `api/openapi.yaml`. This file pins
down the **behaviour** of the simulator, the poller, retention, metrics and
the two endpoints. The implementation and the black-box tests are both
written from it.

## Overview
```
poller (cmd/poller, one instance)
  loop: wait → source.Fetch(ctx, bbox) → write in one tx → NOTIFY → record
  retention goroutine: partitions ahead, drop old ones
api: /live/status (poll_runs), /live/aircraft (aircraft = current state)
```

## 1. `PositionSource` (`backend/internal/live`)
```go
type PositionSource interface {
    Name() string                                   // "replay", later "opensky", "adsblol"
    Fetch(ctx context.Context, area BBox) (Snapshot, error)
}

type BBox struct{ MinLon, MinLat, MaxLon, MaxLat float64 }

type Snapshot struct {
    ObservedAt       time.Time        // the source's time for this snapshot (UTC, whole seconds)
    States           []State
    CreditsRemaining *int             // nil when the source has no credit system
}

type State struct {
    ICAO24, Callsign, OriginCountry string   // callsign/country "" when unknown
    Lat, Lon                       float64
    BaroAltitudeM, VelocityMS      *float64  // nil when unknown
    HeadingDeg, VerticalRateMS     *float64
    OnGround                       bool
    ObservedAt                     time.Time // per state; may be older than Snapshot.ObservedAt
}

// Errors the poller treats specially (sources wrap them with %w):
var ErrRateLimited = errors.New("rate limited") // see RateLimitError for Retry-After
type RateLimitError struct{ RetryAfter time.Duration }
```
- **`Fetch` returns only aircraft inside `area`,** boundaries inclusive.
- **`ICAO24` is lowercase 6-digit hex.** States with an invalid address, or
  latitude/longitude out of range, are dropped by the poller, which counts
  them in a metric.
- **`LIVE_SOURCE` chooses the source** (default `replay`). M5 implemented
  only `replay`; the real sources (`adsblol`, `opensky`, `recorded`) came
  in M6 (docs/specs/live-sources.md).

## 2. The simulator (`replay` source)
Simulated traffic on the real route network: no external calls, no
licensing limits, deterministic.

- **Deterministic:** the snapshot is a **pure function of (seed, time,
  routes table)**. The same `LIVE_SIM_SEED` and the same clock time give
  identical states. Restarting the poller doesn't change where aircraft are.
- **Fleet:** `LIVE_SIM_AIRCRAFT` aircraft (default 6000) worldwide, each
  with a fixed `icao24`. Its starting airport is drawn from airports with
  departures, weighted by route count, so hubs get more traffic.
- **An aircraft's day:** an endless sequence of legs. Each leg is a real row
  of `routes` (codeshare rows excluded), from the airport where the last leg
  ended.
  - The next route is chosen deterministically from (seed, aircraft, leg
    number) among the routes leaving that airport. If none, it flies back the
    way it came.
  - Between legs it is **on the ground for 40 min** (the turnaround), at the
    airport's location, velocity 0.
  - Each aircraft starts at a deterministic offset into its cycle, so they
    don't all depart at once.
- **Flight model** (simple but physically plausible):
  - The path is the great circle between the airports.
  - The duration is the distance divided by the cruise speed of 230 m/s
    (828 km/h), plus 10 min.
  - Altitude rises linearly to the cruise altitude over the first 200 km and
    falls linearly over the last 200 km. Cruise altitude is
    `min(11000 m, distance_km × 30 m)`, so short hops stay low.
  - Speed ramps from 75 m/s to 230 m/s over the first 30 km and back over the
    last 30 km. Progress along the path is consistent with that speed profile.
  - `heading_deg` is the great-circle bearing at the current point,
    in [0, 360). `vertical_rate_ms` is the altitude's rate of change.
  - On the ground: `on_ground=true`, velocity 0, altitude 0, heading and
    vertical rate null.
- **Identity:**
  - `callsign` is the ICAO code of **the current leg's airline** plus a 1–4
    digit flight number, stable per (aircraft, leg), e.g. `ELY315`; it's
    `SIM` plus digits when the airline has no ICAO code. On the ground it
    keeps the callsign of the leg just flown.
  - `origin_country` is that airline's country name, or empty.
  - `icao24` is derived from (seed, aircraft index). It's unique within the
    fleet and lowercase hex.
- **The fleet is built once** from the `routes` table at startup. It's
  rebuilt only if the poller restarts. Changing data under a running
  simulator is out of scope.

**Properties the tests can check** (without reimplementing the model):
- Same seed and time → same snapshot. Different seeds → different fleets.
- Every state is inside the requested bbox. Count ≈ fleet share in the box.
- **In cruise** (altitude at the cruise level), two snapshots Δt = 10 s apart:
  - displacement / Δt is within 5% of `velocity_ms`
  - the displacement's bearing is within 5° of `heading_deg`
- `0 ≤ altitude ≤ 11000`. `on_ground=true` means within 3 km of an airport
  and velocity 0.
- An airborne aircraft is close to the great circle of a route that exists
  in `routes`: `d(src, p) + d(p, dst) ≤ d(src, dst) × 1.01` for some route.

## 3. The poller (`backend/cmd/poller`)
**One instance:**
- At startup it takes `pg_try_advisory_lock(<fixed key>)` on a dedicated
  connection, and holds it for its lifetime.
- If the lock is taken, it logs "another poller holds the lock", retries
  every 10 s, and doesn't poll.
- It releases the lock (by closing the connection) on shutdown.

**The loop:**
1. **Wait** for the next delay (see pacing). The first poll is immediate.
2. **Fetch** `source.Fetch(ctx, LIVE_BBOX)`, with a per-poll timeout of
   `LIVE_FETCH_TIMEOUT` (default 20 s).
3. **On success, write in one transaction:**
   - `INSERT` a `poll_runs` row (`status='ok'`, counts, credits) and get its
     id.
   - **Positions:** `COPY` the states into a temporary staging table, then
     `INSERT INTO positions ... SELECT ... ON CONFLICT DO NOTHING`. A source
     may report the same `(icao24, observed_at)` twice, and COPY can't skip
     duplicates itself.
   - **Upsert `aircraft`:** insert, or update all state columns and
     `last_seen`. `first_seen` is kept, and it only moves forward (an older
     report never overwrites a newer one).
   - `SELECT pg_notify('positions', '<poll_run id>')`. The notification is
     delivered at commit.
4. **On failure:** insert a `poll_runs` row with `status='rate_limited'` (for
   `ErrRateLimited`) or `'error'`, `aircraft_count=0`, and a short `error`.
   Nothing else is written.
5. **States older than the newest existing partition** (or with no
   partition for their day) are dropped and counted. They never fail the
   poll.

**Pacing** (`NextDelay`, a pure function, unit-tested with a fake clock):

| Situation | Delay |
|---|---|
| Success | `LIVE_POLL_INTERVAL` (default 60 s) |
| Success, credits known | `max(interval, time to the daily credit reset / (credits / LIVE_CREDITS_PER_POLL))`: spread what's left over what's left of the day. The reset is 00:00 UTC. |
| Error | exponential: `interval × 2^(n-1)` for the n-th consecutive failure, capped at `LIVE_MAX_BACKOFF` (default 10 min), with ±20% jitter |
| Rate limited | `RetryAfter` if the source gave one (plus the same jitter), otherwise as Error, but never below 60 s |

- **A success resets the failure count.**
- **There is never a tight loop:** the minimum delay is 1 s, whatever the
  configuration.

**Shutdown:** on SIGTERM or SIGINT the context is cancelled. An in-flight
fetch or transaction is abandoned and rolled back, the lock is released,
and the process exits 0 within 5 s.

## 4. Retention and partitions
- **At startup** (before the first poll) **and every hour,** the poller:
  - creates the missing partitions for **today and tomorrow** (UTC), named
    `positions_YYYYMMDD`, covering `[day 00:00, next day 00:00)`;
  - drops partitions whose upper bound is older than `now - LIVE_RETENTION`
    (default `48h`);
  - deletes `poll_runs` rows and `aircraft` rows (by `last_seen`) older than
    `LIVE_RETENTION`.
- Creating and dropping are idempotent: two runs in a row do nothing the
  second time.
- **Sizing:**
  - The default box is the whole world (since M7: visitors pick their own
    area from what is collected, docs/specs/live-ui.md §2a). The replay
    fleet is 6,000 aircraft × 1,440 polls a day (every 60 s): about
    8.6 M position rows a day.
  - At about 200 B a row with indexes (measured in M5), that's about
    1.7 GB a day. With 48 h retention and daily partitions, 3.5–5.2 GB sit
    on disk (up to nearly 3 days just before a drop). Lower it with
    `LIVE_SIM_AIRCRAFT`, `LIVE_RETENTION` or a smaller `LIVE_BBOX`.
  - Until M7 the default box was Europe and the Middle East
    (`-25,10,65,72`, about 2,000 aircraft, 0.6 GB a day).
  - The default was 30 s during M5 (2.3–3.5 GB); it moved to 60 s to keep
    the laptop's disk use down. Aircraft move about 14 km between polls at
    cruise speed, which the UI can smooth.
  - Real trackers tier their storage (hot, downsampled, cold); this project
    keeps only the hot tier.

## 5. Configuration (`.env`)
| Variable | Default | Meaning |
|---|---|---|
| `LIVE_SOURCE` | `replay` | Position source |
| `LIVE_BBOX` | `-180,-90,180,90` | Area collected: `minLon,minLat,maxLon,maxLat` (the whole world; adsb.lol needs a small box) |
| `LIVE_POLL_INTERVAL` | `60s` | Base delay between polls |
| `LIVE_FETCH_TIMEOUT` | `20s` | Per-poll timeout |
| `LIVE_MAX_BACKOFF` | `10m` | Backoff cap |
| `LIVE_CREDITS_PER_POLL` | `4` | Credits one poll costs (used from M6) |
| `LIVE_RETENTION` | `48h` | How long positions, poll runs and aircraft are kept |
| `LIVE_SIM_AIRCRAFT` | `6000` | Simulated fleet size, worldwide |
| `LIVE_SIM_SEED` | `1` | Simulator seed |
| `POLLER_METRICS_ADDR` | `:9092` | Poller metrics listener (internal; `""` disables) |

## 6. Poller metrics (`contrail_poller_*`)
| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `contrail_poller_polls_total` | counter | `source`, `status` | Polls by outcome (`ok`, `rate_limited`, `error`) |
| `contrail_poller_poll_duration_seconds` | histogram | `source` | Fetch plus write |
| `contrail_poller_aircraft` | gauge | `source` | Aircraft in the last successful poll |
| `contrail_poller_last_success_timestamp_seconds` | gauge | `source` | Unix time of the last success; staleness = `time() - this` |
| `contrail_poller_next_delay_seconds` | gauge | | The delay pacing chose last |
| `contrail_poller_credits_remaining` | gauge | `source` | Only set when the source reports credits |
| `contrail_poller_rows_written_total` | counter | `table` (`positions`, `aircraft`) | Rows written |
| `contrail_poller_states_dropped_total` | counter | `reason` (`invalid`, `no_partition`) | States not stored |
| `contrail_poller_partitions` | gauge | | Existing `positions` partitions |
| `contrail_poller_lock_held` | gauge | | 1 while this process holds the advisory lock |

Plus the Go runtime and process collectors, on a private registry.

## 7. API: `/live/status`
- Built from `poll_runs` only:
  - `source`, `last_poll_at`: from the newest row
  - `last_success_at`, `aircraft`: from the newest `ok` row
  - `polls_last_hour`, `failures_last_hour`: counts with
    `started_at > now - 1h` (failures are `status <> 'ok'`)
- **`state`:**
  - `no_data` if there are no rows
  - `live` if `staleness_s ≤ 180`
  - `delayed` if `≤ 900`
  - `down` otherwise
- `simulated` is true when `source = 'replay'`.
- With no rows, the timestamps and `staleness_s` are `null` and the counts 0.
- **Not cached:** no ETag, `Cache-Control: no-store`. It is still counted
  in the API metrics.

## 8. API: `/live/aircraft`
- **Reads `aircraft`:** rows with `last_seen ≥ now - max_age_s` whose
  location is inside the bbox (boundaries inclusive), ordered by `icao24`
  then `source`.
- **`limit`** (default 5000): if more rows match, return the first `limit`
  and set `truncated: true`.
- **`bbox` is optional.** Without it, the whole world. **400 when:**
  - it isn't exactly 4 comma-separated numbers;
  - a latitude is outside [-90, 90] or a longitude outside [-180, 180];
  - `minLat > maxLat` or `minLon > maxLon` (the antimeridian isn't supported:
    split the box).
- **Other parameters:** `max_age_s` outside 10–900 gives 400, and `limit`
  outside 1–10000 gives 400.
- **Fields:**
  - `as_of` is the server time.
  - `age_s = floor(as_of − last_seen)` in seconds.
  - Coordinates are rounded to 6 decimals; altitude, velocity and vertical
    rate to 1; heading to 1.
  - `callsign` and `origin_country` are `null` when empty.
- **Not cached:** no ETag, `Cache-Control: no-store`.
- **Performance target:** about 6,000 aircraft rows, with a bbox query
  under 20 ms at the database (GiST on `location`, index on `last_seen`).

## 9. Compose
- **Service `poller`** (built from `backend`, entrypoint `/poller`), always
  on in the default stack. It `depends_on` `migrate` and reads the variables
  above.
- **Metrics:** `:9092`, internal only, scraped by Prometheus (job `poller`).
- **Dashboard:** "Contrail · Live ingestion".
  - polls by status
  - staleness (`time() - last_success`)
  - aircraft
  - next delay
  - rows written per second
  - dropped states
  - partitions

## 10. Later (not M5)
- **Recorded replay** (a second replay mode, after M6): record real source
  responses and play them back.
  - OpenSky's terms limit redistribution, so recordings stay local
    (git-ignored, under `data/recordings/`) and are never used in CI.
  - The simulator remains the default and the CI source.
- **Privacy, for real sources (M6):** filter out aircraft on owner opt-out
  lists (the FAA's LADD and PIA programmes) before storing.
- **M7:** `/live/stream` (SSE pushed by `LISTEN positions`),
  `/live/aircraft/{icao24}/track` (reads `positions`), and the globe UI.
