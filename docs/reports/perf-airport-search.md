# Report: airport search performance

**Context:** the M4 load test showed `/airports?q` as the slowest endpoint
(p95 ~200 ms). Spec: [api-static.md](../specs/api-static.md), "Search
performance". These numbers are the baseline for the planned control-group
comparison at the end of the milestones, now done:
[perf-control-group.md](perf-control-group.md).

## Cause
- A search ranks every matching airport by trigram similarity, then keeps
  one page.
- A short word that appears in most names ("air" in "Airport", "Airfield",
  "Airstrip") matches **43,439 of 49,344** airports. Scoring and sorting all
  of them took ~170 ms in Postgres.
- Specific terms ("lhr", "london") match a few rows and were already fast.

## Options measured (psql, median of 5)
| Option | Broad words | Specific terms | Verdict |
|---|---|---|---|
| Always the GiST index walk | 11–18 ms | 1–4 → ~20 ms | Simple, but slows the common case |
| Hybrid: probe, then plain or broad | 17–36 ms | ≈ unchanged | **Chosen** |
| No substring search for short terms | fast | fast | Changes results; rejected |

## What was built
- **Migration 00004:** GiST trigram indexes on `lower(name)` and
  `lower(municipality)`.
  - They're on `lower(...)` on purpose. On the plain columns, the planner
    used them for ordinary `%` filtering too, where GIN is faster ("london"
    went from 3 to 10 ms).
  - Size: 6.1 MB + 3.6 MB.
- **`CountAirportMatches`:** a probe that counts substring matches,
  capped at 800.
  - The first version also counted similarity (`%`) matches. That cost as
    much as the search itself, so medium terms got ~15 ms slower. Substring
    matches alone are what make a term broad.
- **`SearchAirportsBroad`:** ranks only three small candidate sets: exact
  code matches, and the first page in name order and in municipality
  order. Same rows, order and cursors as the plain query.
- **The switch point (800):** below it, the plain query costs less than the
  broad one's fairly flat ~20 ms.

## Verified
- **`TestSearchQueriesAgree`:** about 2,000 synthetic airports with shared
  words and many ties. 14 terms × 5 filters × page sizes 1 and 7, following
  cursors for up to 10 pages. Both queries must return identical pages.
- **The test can fail:** it caught two deliberately planted bugs (a
  reversed municipality order, a wrong id tie-break).
- **`TestSearchPicksQuery`:** a fake store checks that the probe's count
  picks the query.
- The full suite, lint and `sqlc diff` are clean.

## Results through the API (ms, 30 requests per term, local laptop)
| Term | Before median | Before p95 | After median | After p95 |
|---|---|---|---|---|
| lhr | 4.0 | 5.0 | 4.6 | 5.6 |
| kennedy | 5.3 | 6.0 | 5.2 | 6.6 |
| london | 6.2 | 6.8 | 6.1 | 7.2 |
| new | 8.0 | 9.8 | 7.2 | 7.9 |
| tel | 8.3 | 29.8 | 8.1 | 11.4 |
| king | 14.4 | 29.6 | 15.2 | 25.0 |
| lon | 12.5 | 13.8 | 13.7 | 16.4 |
| santa | 20.0 | 21.7 | 20.5 | 22.8 |
| inter | 20.2 | 21.5 | 22.1 | 23.4 |
| int | 19.4 | 23.2 | 19.6 | 22.2 |
| port | 195.3 | 199.8 | 24.8 | 37.9 |
| air | 210.7 | 216.9 | 33.6 | 41.8 |
| a | 209.5 | 218.2 | 26.2 | 38.4 |

Repeat runs vary by about ±5 ms. In two more runs, the broad words had
medians of 16–26 ms.

## Lessons
- **Postgres plans with literals and with parameters can differ.** The app
  uses prepared statements, so measure through the API as well as in psql.
- **Two indexes on one column compete.** The planner picks by estimated
  cost, which isn't always the faster one in practice.
- **A probe has to be much cheaper than what it guards.** Otherwise it
  only adds its own cost to the request.
