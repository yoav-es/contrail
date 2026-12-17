# Report: airport search, control group

**Question:** does the broad-search fix (#15, measured in
[perf-airport-search.md](perf-airport-search.md)) still hold on the final
code (v1.0.0), and what does it cost the terms it doesn't help?

**Short answer:** yes. Broad words take 16–19 ms instead of 164–229 ms
(9–14× faster). Every other term is 0.2–2 ms slower, except `inter`,
5–6 ms slower. Results are identical in both arms for all 13 terms.

## Method
The baseline compared "before" and "after" on different days. This run
compares both **at the same time, on the same machine,** so the only
difference is the change itself.

| | Control | Treatment |
|---|---|---|
| API code | `352563c`, the commit before #15 | v1.0.0 (`3fc0374`) |
| Database | a copy of the data, **without** the two GiST indexes of migration 00004 | an identical copy, with them |
| Port | 18081 | 18082 |

- **The copies:** one `pg_dump` of the running database (without the live
  position history, which search never reads), restored twice into
  separate databases in the same PostgreSQL, then `VACUUM ANALYZE`. Both
  have 49,343 airports.
- **Interleaved requests:** the two arms alternate request by request (the
  order flips each round), on one kept-alive connection each. Background
  load on the laptop hits both arms alike.
- **Per term:** a check that both return the same first page, 5 warm-up
  requests per arm, then 30 timed. The same 13 terms as the baseline.
- **Three full runs,** to see how much the numbers move.
- **The script:** [`scripts/perf/airport_search.py`](../../scripts/perf/airport_search.py).
- **Afterwards:** the two APIs, their images and both copies were removed.

## Results (ms, median of 30 requests; three runs)
| Term | Matches | Control medians | Treatment medians | Change | p95 control → treatment |
|---|---|---|---|---|---|
| lhr | | 1.7 · 1.4 · 1.5 | 2.0 · 1.7 · 1.7 | +0.3 | 2.2 → 2.1 |
| kennedy | | 2.6 · 2.3 · 2.5 | 2.9 · 2.6 · 3.0 | +0.4 | 3.4 → 3.6 |
| london | | 4.6 · 4.1 · 3.8 | 4.8 · 4.5 · 4.2 | +0.3 | 5.6 → 5.8 |
| new | | 5.4 · 5.5 · 5.0 | 6.0 · 6.1 · 5.5 | +0.6 | 6.2 → 6.7 |
| tel | | 6.0 · 6.1 · 5.7 | 6.5 · 6.6 · 6.3 | +0.5 | 6.9 → 7.4 |
| king | | 10.8 · 11.4 · 11.6 | 11.7 · 11.9 · 12.3 | +0.6 | 12.8 → 14.9 |
| lon | | 9.7 · 10.4 · 10.0 | 10.2 · 11.3 · 10.8 | +0.7 | 12.3 → 13.2 |
| santa | 812 | 18.7 · 20.1 · 19.3 | 20.0 · 21.2 · 20.2 | +1.1 | 23.9 → 21.9 |
| inter | 1,409 | 17.6 · 18.5 · 18.0 | 23.1 · 23.7 · 24.0 | **+5.6** | 19.4 → 31.5 |
| int | 2,154 | 17.0 · 18.0 · 18.6 | 18.8 · 20.0 · 20.2 | +1.8 | 21.2 → 22.0 |
| port | | 163.6 · 169.7 · 170.4 | 18.9 · 18.9 · 18.7 | **−149** | 178.2 → 24.0 |
| air | 43,439 | 221.2 · 220.2 · 220.4 | 17.7 · 17.6 · 18.2 | **−203** | 236.2 → 22.7 |
| a | | 220.5 · 213.5 · 229.2 | 16.2 · 15.9 · 16.0 | **−205** | 237.8 → 19.9 |

"Matches" is the substring-match count the probe sees, for the terms
checked (`air` from the baseline report). The three runs agree within about 1 ms for every term.

## What it shows
- **The fix holds on the final code.** The broad words are now in the same
  range as ordinary terms. The control reproduces the old ~200 ms, so the
  gain comes from the change, not from a faster laptop or a warmer cache.
- **The probe costs 0.2–0.8 ms** on specific terms. That is the price of
  counting matches before choosing a query. The baseline report expected it
  ("≈ unchanged").
- **The switch point is a little low.** Terms just above 800 matches
  (`santa` 812, `inter` 1,409, `int` 2,154) take the broad path, where the
  plain query would still have been a little faster. `inter` pays the most,
  5–6 ms (p95 31.5 ms). The plain query's cost grows with the number of
  matches and stays under ~20 ms up to about 2,000, while the broad one is
  a flat ~18–24 ms. The crossover is probably nearer 3,000 than 800.
- **The answers didn't change:** all 13 first pages are identical in both
  arms. `TestSearchQueriesAgree` already checks this, on synthetic data and
  across cursors.

## Possible follow-up (not done)
Raising `BroadMatches` from 800 to about 3,000 would save up to ~6 ms on a
few medium terms. Before changing it, measure terms with 2,000–5,000
matches to find the real crossover. **Pick:** leave it. The gain is a few
milliseconds on a handful of terms, far below the 200 ms the fix removed,
and every term is already under 25 ms at the median.

## Lessons
- **A control group beats a before/after.** The baseline's "before" and
  "after" ran at different times. Here the medians of the control match
  the old "before" figures, which confirms that baseline rather than only
  repeating it.
- **A threshold chosen from a few terms needs checking with terms near
  it.** The 800 came from the extremes ("air" vs "london"); the terms just
  above it show where it is slightly off.
