# M6 report: live sources

**Built by:**
- **Builder agent:** the sources, privacy, recording and the poller wiring.
- **Tester agent:** black-box e2e tests, written from the spec only.
- **Lead:** research, the contract, Compose, the dashboard, integration,
  the real run and the docs.

**Module doc:** [M6-live-sources.md](../modules/M6-live-sources.md)

## What was done
- **`opensky`:**
  - OAuth2 client credentials, an anonymous mode, and one retry after a 401
  - state vectors read by index
  - credits from `X-Rate-Limit-Remaining`, and a 429 using
    `X-Rate-Limit-Retry-After-Seconds`
  - an area-based credit cost
  - **Built and tested against fakes only (see "Changes from the plan").**
- **`adsblol`:**
  - a circle (at most 250 nm) around the box centre, filtered back to the
    box
  - unit conversions and the `dbFlags` privacy bits
  - its own daily request budget, seeded from `poll_runs`
  - `Retry-After` as seconds or an HTTP date
- **`privacy`:**
  - drops `pia`, `ladd` and `optout` aircraft before storing
  - lists refreshed in the background with `atomic.Pointer`
  - opt-out file errors name the line
- **`recording`:**
  - `LIVE_RECORD=true` writes hourly NDJSON gzip files, one gzip member per
    snapshot
  - the `recorded` source loops them with a time shift, deterministically
- **Poller:**
  - the filter and recorder hooks
  - automatic credits per poll through the optional `Coster` interface
  - 5 new metric families
  - `Secret` type for credentials
  - startup warnings: OpenSky's terms, anonymous mode, the radius cap
- **Ops:**
  - Compose passes the variables through and mounts `./data/live`
  - 6 new Grafana panels (credits, upstream codes, privacy drops, list age
    and size, recorder)
  - `.env.example`

## Verified
| Check | Result |
|---|---|
| `go test ./...` | All packages pass, including 5 new e2e tests (66 subtests). These cover OpenSky with fake OAuth, 401 retry, 429, anonymous mode; adsb.lol mapping and units, budget across a restart, radius cap; privacy via flags, lists and the file; recording then playback; and 20+ startup-error cases. |
| The tester's tests vs the builder's code | **Passed on the first combined run,** with no fixes needed. The ambiguity rulings were sent to the builder while it was still working. |
| gofmt, vet, golangci-lint, `sqlc diff` | Clean |
| **A real run with adsb.lol** (Israel and the eastern Mediterranean, keyless) | **43 real aircraft.** Qatar, Etihad, Brussels Airlines and others at 11–12.5 km and 255–279 m/s; 2 on the ground at taxi speed. `/live/status`: `adsblol`, `simulated:false`, `live`. 3 requests used (the budget shows 497). |
| Secrets | A test checks that the OpenSky secret and the adsb.lol key never appear in logs, metrics or poll errors |

## Problems and solutions
| Problem | Solution |
|---|---|
| **OpenSky's terms:** "use of the REST API in any operational capacity — including … automated system (even if only internal) — requires a previous written agreement". The owner read this by hand, because the page refuses automated readers. | Owner decision: **adsb.lol is the real source we run.** OpenSky stays built (OAuth2 is worth showing) and is tested against fakes. Selecting it logs a warning. We never called the real OpenSky API. |
| adsb.lol has no bounding-box endpoint, only circles up to 250 nm | A circle around the box centre, then filtering to the box. A warning appears when the cap applies. Suggested box: `31.5,29.5,37.5,34.5`. |
| adsb.lol publishes everything, including PIA and LADD aircraft | We drop them before storing, using its own `dbFlags` |
| The library's caching OAuth2 token source keeps its creation context, so a hung token server would ignore our fetch timeout | The source caches the token itself, using `Token.Valid()` |
| slog's JSON handler printed a raw secret inside a struct (a test caught it) | `Secret.MarshalText` as well as `String` and `LogValue` |
| **2 of the first 3 real polls failed** with `TLS handshake timeout` | It didn't happen again: curl from the host, curl on the Compose network and a Go probe (with and without post-quantum key exchange) all succeeded. The third poll worked. M5's backoff handled it as designed (60 s, then 122 s). Open item 1. |
| Both agents edited the same old M5 subtest ("not implemented until M6") | Kept the tester's version |
| The intermediate builder commits don't all build | The tip builds, and the PR is squash-merged, so main never sees them |

## Changes from the plan
- **OpenSky goes from "primary" to "built, not run"** because of its terms.
  adsb.lol is the real source we run. The PLAN's data-source table is
  updated.
- **Recorded replay is in M6** (it was "after M6").
- The PIA/LADD lists are fetched only for OpenSky. adsb.lol carries its
  own flags.

## Agents and cost
| Agent | Tokens | Time |
|---|---|---|
| Research (web fetch) | ~40k | 1 min |
| Builder | ~205k | 20 min |
| Tester | ~154k | 11 min |
| **Total** | **~400k** | (estimate was 350–450k) |

## Open items
1. **Intermittent TLS timeouts to adsb.lol.** Watch
   `upstream_requests_total{code="error"}` on the dashboard. If it keeps
   happening, try forcing IPv4, or a longer `TLSHandshakeTimeout`.
2. **Coverage:** adsb.lol covers one 250 nm region per poll. A free key
   (1,000 requests a day) would allow polling once a minute.
3. **Attribution in the UI** (M7) and the README (M8):
   - "Data: adsb.lol (ODbL)"
   - OpenSky's citation, if it's ever run
4. **OpenSky:** run it only with a written agreement from OpenSky
   (contact [at] opensky-network.org).
5. **Linux bind mount:** the poller runs as the distroless `nonroot` user,
   so on Linux `./data/live` must be writable by uid 65532 for
   `LIVE_RECORD=true`. This isn't an issue on Docker Desktop.
