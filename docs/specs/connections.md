# Spec: connections (M4)

`api/openapi.yaml` (`GET /connections`) defines the shapes. This file pins
down the **behaviour**. The implementation and the black-box tests are both
written from this file plus the OpenAPI spec. Examples use the
`static_small` fixture. Every number below was checked with SQL against it.

## What it answers
"Which ways are there to get from A to B with at most N changes of plane?"
The data has no schedules, times or prices, so an itinerary is a **path
through the route network**, not a bookable trip. The UI says so.

## Parameters and errors
- `from` and `to` are airport codes, resolved exactly like
  `/airports/{code}`: IATA or ident/ICAO, case-insensitive.
- **400:**
  - `from` or `to` missing, or malformed (same pattern as `AirportCode`)
  - `from` and `to` resolve to the **same airport** (`TLV` and `LLBG`)
  - `max_stops` not in 0–2, `max_detour` not in 1–3, `limit` not in 1–50,
    `same_airline` not a boolean
- **404:** `from` or `to` is not a known airport. `detail` names the code.
- **No path is not an error:** 200 with `items: []`.

## The graph
- **Nodes:** airports. **Edges (legs):** distinct (src, dst) airport pairs
  that have at least one route row. A leg lists every airline with a route
  row for that pair, with that row's `codeshare` and `stops`.
- **Codeshare rows count as legs.** They are flagged, not hidden.
- **A leg's `distance_km`** is the routes' `distance_km` (all rows for a
  pair have the same value).
- **Edges are directed.** TLV→IST exists, IST→TLV doesn't.

## Which itineraries are returned
1. **Shape:** 1 to `max_stops + 1` legs, chained (`leg[i].dst = leg[i+1].src`),
   starting at `from`, ending at `to`.
2. **Simple paths only:** no airport appears twice in one itinerary.
3. **Detour cap:** keep only itineraries with
   `total_distance_km ≤ max_detour × direct_distance_km`, where
   `direct_distance_km` is the great-circle distance from `from` to `to`
   (PostGIS `ST_Distance` on the geography points, ÷ 1000), whether or not
   a direct route exists. The comparison uses unrounded values.
4. **`same_airline=true`:** keep only itineraries where at least one airline
   has a route row on **every** leg. Each leg's `airlines` then lists only
   those common airlines.
5. **One itinerary per airport sequence.** The airlines are inside the legs,
   so TLV→LHR→JFK appears once, not once per airline combination.

## Order, limit and numbers
- **Order:** `total_distance_km` ascending, then `stops` ascending, then the
  sequence of airport idents compared lexicographically (a deterministic
  tie-breaker).
- **`limit`** (default 20) is applied after sorting.
- `stops` = number of legs − 1. A route row's own `stops` (e.g. IST→JFK has
  1) does **not** count towards `max_stops`; it is shown on the leg airline.
- **Rounding:** distances to 1 decimal, `detour_factor` to 3 decimals.
  `total_distance_km` is the sum of the **unrounded** leg distances, then
  rounded. `detour_factor` = unrounded total ÷ unrounded direct.
- Airlines within a leg are ordered by name.

## Examples (fixture)
`direct_distance_km` for TLV→JFK is **9136.9**.

**`/connections?from=TLV&to=JFK&max_stops=2`** returns 8 itineraries
(the 9th, TLV-LHR-DXB-JFK at 2.202, is over the 1.5 cap):

| # | Path | total_distance_km | detour_factor | stops |
|---|---|---|---|---|
| 1 | TLV-JFK | 9136.9 | 1.000 | 0 |
| 2 | TLV-LHR-JFK | 9147.7 | 1.001 | 1 |
| 3 | TLV-FRA-JFK | 9161.5 | 1.003 | 1 |
| 4 | TLV-FRA-LHR-JFK | 9166.6 | 1.003 | 2 |
| 5 | TLV-IST-JFK | 9211.5 | 1.008 | 1 |
| 6 | TLV-FRA-IST-JFK | 12843.3 | 1.406 | 2 |
| 7 | TLV-DXB-JFK | 13155.3 | 1.440 | 1 |
| 8 | TLV-DXB-LHR-JFK | 13192.7 | 1.444 | 2 |

- **Default `max_stops=1`:** rows 1, 2, 3, 5, 7 (5 itineraries).
- **`max_stops=0`:** row 1 only. Its leg lists El Al (LY).
- **`max_detour=3`, `max_stops=2`:** 9 itineraries, the last TLV-LHR-DXB-JFK
  at 20119.7 km, detour 2.202.
- **Leg airlines:** the TLV→FRA leg lists El Al (`codeshare: true`) and
  Lufthansa (`codeshare: false`), ordered by name: El Al first.
- **`same_airline=true&max_stops=2`:** 5 itineraries:
  - TLV-JFK (El Al)
  - TLV-LHR-JFK (British Airways)
  - TLV-FRA-JFK (Lufthansa)
  - TLV-FRA-IST-JFK (Lufthansa; the IST→JFK leg has `stops: 1`)
  - TLV-DXB-JFK (Emirates)

  Every leg lists only that one airline.
- **No path:** `from=LLHZ&to=JFK` (LLHZ has no routes) gives 200 with `items: []`.
- **Errors:** `from=TLV&to=LLBG` gives 400. `from=XXX&to=JFK` gives 404.
  `max_stops=3` gives 400.

## Implementation notes (not observable, but required)
- **Two engines behind one Go interface**, chosen by `CONNECTIONS_ENGINE`:
  - `sql`: one query per request (a recursive CTE or explicit joins).
  - `memory`: an adjacency map built from the routes table, held in the
    data snapshot (see `stats-cache.md`) and rebuilt with it.
  Both must return identical results for the same data, and a test runs
  both against the fixture and compares them.
- **Pruning (memory engine):** while extending a partial path, skip it when
  `distance_so_far + great_circle(current, to) > max_detour × direct`. The
  remaining straight line is a lower bound (an admissible heuristic, the A*
  idea), so this never drops a valid itinerary.
- **Benchmark:** `go test -bench` for both engines on the real data, with a
  set of airport pairs including big hubs (LHR→SYD, JFK→BKK) and a pair with
  no path. The results go in the M4 report, and the faster engine becomes
  the default.

## Clarifications (decided during integration)
1. **Order of checks:** parameter validation first (400), then the codes
   are resolved (404, `from` before `to`), then the same-airport check (400).
2. **Booleans** accept only `true` and `false`; `same_airline=1` is a 400,
   as in M2.
3. **`max_detour=1` keeps the direct route.** The cap is widened by a
   relative 1e-9 so floating-point rounding never drops it.
4. **Pruning bound:** the memory engine uses 0.99 × the haversine distance
   (on a sphere) as the remaining-distance lower bound. PostGIS measures on
   the ellipsoid, which can be up to about 0.5% shorter, so the 0.99 keeps
   the bound admissible.

