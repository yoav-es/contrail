# Spec: live sources (M6)

> **Decision (2026-12-17):** OpenSky's terms say that "use of the REST API
> in any operational capacity — including integration into a live product,
> service, or automated system (even if only internal) — requires a previous
> written agreement". We have none, so **adsb.lol is the real source we
> run**. The OpenSky client is built and tested against fake servers only,
> and selecting it logs a warning at startup (§11).

M6 adds real position sources behind the `PositionSource` interface from
M5 ([live-ingestion.md](live-ingestion.md)), plus a privacy filter and
recorded replay. Nothing downstream of the source changes: the schema, the
write transaction, retention, `/live/*` and the dashboard stay as they are.

```
source.Fetch ──▶ Valid() ──▶ privacy filter ──▶ recorder (optional) ──▶ write tx
 opensky        (M5)        drops opted-out     data/live/recordings
 adsblol                    aircraft
 recorded
 replay
```

**Facts this spec relies on** (read from the providers' docs on 2026-12-17):
- OpenSky's REST docs: https://openskynetwork.github.io/opensky-api/rest.html
- adsb.lol's API docs: https://www.adsb.lol/docs/open-data/api/
- adsb.lol's schema: https://api.adsb.lol/api/openapi.json

The tests never call either service: they use fake servers built from
these shapes.

## 1. Contract changes in `internal/live`
These are already in `source.go`; implementations must use them as is.

```go
// State gains:
Privacy PrivacyFlags // set by sources that know it (adsb.lol); 0 otherwise

type PrivacyFlags uint8
const (
    PrivacyPIA  PrivacyFlags = 1 << iota // FAA Privacy ICAO Address programme
    PrivacyLADD                          // FAA Limiting Aircraft Data Displayed
)

// Coster is an optional interface. A source whose polls cost credits
// implements it, and the poller uses it for pacing, unless
// LIVE_CREDITS_PER_POLL is set.
type Coster interface{ CreditsPerPoll(area BBox) int }

// Filter decides which states may be stored. The poller applies it after
// Valid() and before recording and writing. reason is a short metric label.
type Filter interface{ Keep(s State) (ok bool, reason string) }

// Recorder stores snapshots after filtering (recorded replay, §6).
type Recorder interface{ Record(ctx context.Context, snap Snapshot) error }
```
- **`CheckSourceName` accepts** `replay`, `opensky`, `adsblol` and
  `recorded`.
- **`/live/status` `simulated`** is `true` for `replay` and `recorded`
  (data that is not live now), `false` for `opensky` and `adsblol`.

## 2. OpenSky source (`internal/live/opensky`)
- **Name:** `opensky`.
- **Auth:** the OAuth2 client credentials flow, via
  `golang.org/x/oauth2/clientcredentials`.
  - Token URL: `LIVE_OPENSKY_TOKEN_URL`.
  - The library caches the token (30 min) and renews it before it expires.
  - On a `401` from the API, drop the cached token, fetch a new one and
    retry **once**. A second `401` is an error.
  - **Anonymous mode:** with both `OPENSKY_CLIENT_ID` and
    `OPENSKY_CLIENT_SECRET` empty, send no `Authorization` header (400
    credits a day) and log a warning at startup. Exactly one of the two set
    is a startup error.
- **Request:** `GET {LIVE_OPENSKY_URL}/states/all?lamin=&lomin=&lamax=&lomax=`
  - The values are the bbox, formatted with `strconv.FormatFloat(v, 'f', -1, 64)`.
  - No `extended`, no `time`.
- **Response:**
  - The body is `{"time": <unix s>, "states": [[...], ...] | null}`.
  - `null` states means no aircraft: an empty snapshot, not an error.
  - Each state is a JSON array:

  | Index | Field | Mapping |
  |---|---|---|
  | 0 | icao24 | lowercased, trimmed → `ICAO24` |
  | 1 | callsign (may be null) | trimmed → `Callsign` |
  | 2 | origin_country | → `OriginCountry` |
  | 3 | time_position (may be null) | → `ObservedAt`; if null, use 4 |
  | 4 | last_contact | fallback for `ObservedAt` |
  | 5, 6 | longitude, latitude (may be null) | → `Lon`, `Lat`. **If either is null, skip the state.** |
  | 7 | baro_altitude, metres | → `BaroAltitudeM` (null → nil) |
  | 8 | on_ground | → `OnGround` |
  | 9 | velocity, m/s | → `VelocityMS` |
  | 10 | true_track, degrees | → `HeadingDeg` |
  | 11 | vertical_rate, m/s | → `VerticalRateMS` |
  | 12–17 | the rest | ignored. Arrays may be longer or shorter than 18: read by index, and a missing index counts as null. |

  - `Snapshot.ObservedAt` is `time`. `Privacy` is 0.
- **Credits:**
  - `CreditsRemaining` comes from the `X-Rate-Limit-Remaining` header
    (an integer). If the header is absent or not a number, it is nil.
  - `CreditsPerPoll(area)` uses area = (maxLat−minLat) × (maxLon−minLon),
    in square degrees:

    | Area | Credits |
    |---|---|
    | ≤ 25 | 1 |
    | ≤ 100 | 2 |
    | ≤ 400 | 3 |
    | more | 4 |

  - The default box (90° × 62°) costs 4, so 4,000 credits a day pace the
    poller to about one poll every 86 s.
- **Errors:**
  - **`429`:** a `*live.RateLimitError` with `RetryAfter` from
    `X-Rate-Limit-Retry-After-Seconds` (an integer number of seconds). If
    that header is absent or invalid, wrap `live.ErrRateLimited`.
  - **Any other non-2xx:** an error naming the status code, not the body.
  - **Body:** read at most 64 MiB. Malformed JSON is an error.

## 3. adsb.lol source (`internal/live/adsblol`)
- **Name:** `adsblol`.
- **No bounding-box endpoint.** The source asks for a circle and keeps only
  the aircraft inside the bbox.
  - **Centre:** the bbox centre, `((minLat+maxLat)/2, (minLon+maxLon)/2)`.
  - **Radius:** the great-circle distance from the centre to the farthest
    bbox corner, in nautical miles (1 nm = 1852 m), rounded up and capped
    at **250**.
  - **If the cap applies,** log a warning once at startup: coverage is
    250 nm around the centre. With adsb.lol, use a small box.
- **Request:** `GET {LIVE_ADSBLOL_URL}/v2/point/{lat}/{lon}/{radius}`
  - lat and lon have 4 decimals; the radius is an integer.
  - Send header `x-api-key: {ADSBLOL_API_KEY}` only when it is set.
- **Response:**
  - The body is `{"ac": [...], "now": <unix ms>, "total": n, ...}`.
  - A missing or `null` `ac` means no aircraft.
  - Each aircraft maps as follows:

  | Field | Mapping |
  |---|---|
  | `hex` | lowercased. **Skip** it if it starts with `~` (a non-ICAO address). |
  | `flight` | trimmed → `Callsign` |
  | `lat`, `lon` | **Skip** the aircraft if either is missing. `lastPosition` is ignored. |
  | `alt_baro` | A number: feet × 0.3048 → `BaroAltitudeM`. The string `"ground"`: `OnGround = true`, altitude nil. Missing: nil. |
  | `gs` | knots × 0.514444 → `VelocityMS` |
  | `track` | degrees → `HeadingDeg` |
  | `baro_rate` | ft/min × 0.00508 → `VerticalRateMS` |
  | `seen_pos` (fallback `seen`), seconds | `ObservedAt = now − seen_pos`, truncated to whole seconds |
  | `dbFlags` | bit `4` → `PrivacyPIA`, bit `8` → `PrivacyLADD` |
  | — | `OriginCountry = ""` (adsb.lol doesn't provide it) |

  - `Snapshot.ObservedAt` is `now`, truncated to whole seconds.
- **Budget:** adsb.lol sends no counter, so the source counts its own
  requests.
  - The budget is `LIVE_ADSBLOL_DAILY_REQUESTS` (default 500, the
    keyless limit).
  - The quota window is a fixed 24 h bucket aligned to the Unix epoch, which
    is the same as 00:00 UTC.
  - **Every request counts,** whatever its outcome.
  - `CreditsRemaining = budget − used` after the request, never below 0.
  - `CreditsPerPoll` returns 1.
  - **Seed:** `cmd/poller` gives the source the number of today's
    `poll_runs` rows (UTC) for `adsblol`, so a restart doesn't forget
    requests already made.
- **Errors:**
  - **`429`:** a `*live.RateLimitError` with `RetryAfter` from
    `Retry-After`, either seconds or an HTTP date. Without it, wrap
    `live.ErrRateLimited`.
  - Other non-2xx, the size limit and malformed JSON are handled as in
    OpenSky's §2.
- **Rows written:** adsb.lol positions are written with `source = 'adsblol'`
  and no origin country, which the schema allows.

## 4. Pacing with real sources
- **The formula from M5 is unchanged.** M5's credit rule already spreads
  the remaining budget over the rest of the UTC day.
- **Credits per poll:** if `LIVE_CREDITS_PER_POLL` is set, use it.
  Otherwise use `Coster.CreditsPerPoll(bbox)` when the source implements
  it, and 1 when it doesn't.
- **Floor:** never poll more often than `LIVE_POLL_INTERVAL` (60 s).

## 5. Privacy filter (`internal/live/privacy`)
**Aircraft whose owners opted out are not stored.** That means no
`positions` row, no `aircraft` row, and nothing recorded. They are dropped,
not anonymised.

- **Reasons,** checked in this order (the first match wins and is the
  metric label):
  1. `pia`: `State.Privacy & PrivacyPIA`, or the address is on the PIA list
  2. `ladd`: `State.Privacy & PrivacyLADD`, or the address is on the LADD list
  3. `optout`: the address is in the local opt-out file
- **Lists** (`LIVE_PRIVACY_LISTS=adsblol`, the default; `off` disables them):
  - **Source:** `GET {LIVE_ADSBLOL_URL}/v2/pia` and `/v2/ladd`, the same
    response shape as §3. Use the `hex` of every entry, lowercased and
    without `~` entries.
  - **When:** only for sources without their own flags, which today means
    only `opensky`. They're not fetched for `adsblol` (which has flags),
    `replay` (fake aircraft) or `recorded` (filtered when recorded).
  - **Refresh:** every `LIVE_PRIVACY_REFRESH` (default 30 min), in a
    goroutine. The first load happens before the first poll, with a 30 s
    timeout.
  - **On failure,** keep the previous lists and log a warning. If no list
    has ever loaded, polls still run: availability wins, and the age
    metric shows the gap.
  - The requests use `ADSBLOL_API_KEY` if it is set. They are not counted
    against the adsblol source's budget: about 96 requests a day.
- **Opt-out file** (`LIVE_OPTOUT_FILE`, optional):
  - One ICAO24 per line, in hex, any case.
  - Blank lines and text after `#` are ignored.
  - Any other content is a **startup error** naming the line number.
  - It is read once at startup and applies to every source except `replay`.

## 6. Recorded replay (`internal/live/recording`)
- **Recording:** with `LIVE_RECORD=true`, the poller passes every snapshot,
  **after** the privacy filter, to the recorder.
  - **Files:**
    `{LIVE_RECORD_DIR}/{source}-{YYYYMMDD}T{HH}.ndjson.gz`, one per UTC
    hour by `Snapshot.ObservedAt`.
  - **Format:**
    - One JSON object per line:
      `{"observed_at": RFC 3339, "states": [...]}`.
    - The state fields are snake_case versions of `State`, with
      `privacy` left out.
    - Each record is appended as its own gzip member. Multi-member gzip is
      valid, and `compress/gzip` reads it as one stream.
  - **Errors:** a recording error is logged and counted. It never fails
    the poll.
  - `LIVE_RECORD=true` with `replay` or `recorded` is a startup error.
  - **Licence:** recordings are local only. `data/` is git-ignored, and
    they're never used in CI, because OpenSky's terms limit
    redistribution.
- **Playback (source `recorded`):**
  - `LIVE_RECORDING` (default `LIVE_RECORD_DIR`) is a directory, or one
    file. Every `*.ndjson.gz` in it is read at startup and sorted by
    `observed_at`. Duplicate timestamps keep the first. No files, or no
    records, is a startup error.
  - **Loop:** the records repeat with period
    P = last − first + the median gap between records.
  - At time `now`, offset = `now.Unix() mod P` (in seconds), and the source
    plays the latest record whose `observed_at − first ≤ offset`.
  - **Time shift:** all times move by `now − record.observed_at`, so the
    snapshot looks current. Relative state ages are kept.
  - It returns only states inside the bbox. `CreditsRemaining` is nil.
  - It is deterministic: the same files and the same clock give the same
    snapshot.

## 7. Configuration (`.env`)
New variables. The ones from M5 are unchanged, except that
`LIVE_CREDITS_PER_POLL` now defaults to automatic.

| Variable | Default | Meaning |
|---|---|---|
| `LIVE_SOURCE` | `replay` | `replay`, `opensky`, `adsblol` or `recorded` |
| `OPENSKY_CLIENT_ID`, `OPENSKY_CLIENT_SECRET` | empty | OAuth2 client. Both empty means anonymous. **Secrets: `.env` only.** |
| `LIVE_OPENSKY_URL` | `https://opensky-network.org/api` | API base (tests point it at a fake) |
| `LIVE_OPENSKY_TOKEN_URL` | `https://auth.opensky-network.org/auth/realms/opensky-network/protocol/openid-connect/token` | Token endpoint |
| `ADSBLOL_API_KEY` | empty | Optional key (secret) |
| `LIVE_ADSBLOL_URL` | `https://api.adsb.lol` | API base |
| `LIVE_ADSBLOL_DAILY_REQUESTS` | `500` | Daily request budget, 1–1,000,000 |
| `LIVE_CREDITS_PER_POLL` | automatic (§4) | 1–1000 if set |
| `LIVE_PRIVACY_LISTS` | `adsblol` | `adsblol` or `off` |
| `LIVE_PRIVACY_REFRESH` | `30m` | List refresh period, at least 1 m |
| `LIVE_OPTOUT_FILE` | empty | Path to the opt-out file |
| `LIVE_RECORD` | `false` | `true` or `false` |
| `LIVE_RECORD_DIR` | `data/live/recordings` | Recording directory, created if missing |
| `LIVE_RECORDING` | `LIVE_RECORD_DIR` | What `recorded` plays |

- **Startup errors** have the same style as M5's: a clear message, exit 1.
- **Secrets** (`OPENSKY_CLIENT_SECRET`, `ADSBLOL_API_KEY`) are **never
  logged**, not even in error messages or a config dump.
- **No identifying User-Agent:** the HTTP clients use Go's default.

## 8. Metrics (poller, `:9092`)
New series, alongside M5's:

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `contrail_poller_upstream_requests_total` | counter | `source`, `code` | Every HTTP request to a provider. `code` is the status, or `error` for transport errors. Privacy-list requests use `source="adsblol_lists"`. |
| `contrail_poller_privacy_dropped_total` | counter | `source`, `reason` | States dropped by §5 (`pia`, `ladd`, `optout`) |
| `contrail_poller_privacy_list_size` | gauge | `list` | Entries on the `pia` or `ladd` list |
| `contrail_poller_privacy_list_updated_timestamp_seconds` | gauge | — | Last successful list refresh; absent before the first one |
| `contrail_poller_recorded_snapshots_total` | counter | `result` | Recorder writes: `ok` or `error` |

`contrail_poller_credits_remaining` (from M5) is now set for `opensky` and
`adsblol`.

## 9. Compose
- **The poller service** passes the new variables through from `.env`. It
  mounts `./data/live` at `/data/live`, and its `LIVE_RECORD_DIR` is
  `/data/live/recordings`.
- **Paths:** an opt-out file goes in `./data/live/optout.txt`, and is set
  as `LIVE_OPTOUT_FILE=/data/live/optout.txt`.
- **The default is still `replay`.** CI never uses a real source.

## 10. Tests (expectations for builder and tester)
- **Fake providers:** `httptest` servers for the OpenSky token and states
  endpoints, and for adsb.lol's point, PIA and LADD endpoints. No test
  makes a real network call.
- **Unit tests:**
  - the mapping tables in §2 and §3, including nulls, short arrays,
    `"ground"`, `~` addresses and unit conversions
  - the credit table
  - the radius maths and its cap
  - the budget counter and its seed
  - 401-once retry
  - 429 with each header form
  - opt-out file parsing errors
  - the privacy reasons and their order
  - the recorder's file naming and its gzip members
  - playback position, wrap-around and time shift
- **End to end:**
  - the poller binary with `LIVE_SOURCE=opensky` and with `adsblol`,
    pointed at fake servers: the rows land in the database, PIA and LADD
    aircraft never do, and `/live/status` shows `simulated:false`
  - recording then `recorded` playback across a restart
- **Secrets:** a test checks that a secret given in the environment
  doesn't appear in the poller's logs.

## 11. Licence and attribution
- **OpenSky (not run):**
  - **Automated use needs a written agreement.** With `LIVE_SOURCE=opensky`,
    `cmd/poller` logs a WARN at startup: "OpenSky's terms require a written
    agreement for automated use of its REST API; run this source only if
    you have one (see docs/specs/live-sources.md §11)". It does not block
    startup.
  - We don't run it against the real API, not even for a short check.
  - Its API is for "research and non-commercial purposes". This project
    is a non-commercial portfolio, and the data is shown locally, never
    redistributed.
  - Public pages that use its data should cite: Schäfer et al., "Bringing
    Up OpenSky: A Large-scale ADS-B Sensor Network for Research", IPSN
    2014, plus https://opensky-network.org.
  - The UI footer and README get this in M7 and M8.
  - The owner read the terms page by hand (it refuses automated readers).
- **adsb.lol (the real source):** its data is ODbL 1.0. Attribution:
  "Data: adsb.lol (ODbL)", in the same places.
  - **Suggested box:** Israel and the eastern Mediterranean,
    `LIVE_BBOX=31.5,29.5,37.5,34.5`. Its corners are about 214 nm from the
    centre, inside the 250 nm circle.
  - **Pacing:** 500 requests a day means about one poll every 3 minutes,
    or 1 a minute with a free key (1,000 a day).
