# M6: live sources, explained

**What M6 adds:** real aircraft data behind the same `PositionSource`
interface the simulator uses. The database, the API and the dashboard
didn't change.

**Read alongside:**
- [the spec](../specs/live-sources.md)
- [the report](../reports/M6-report.md)
- the code in `backend/internal/live/{opensky,adsblol,privacy,recording}`

## The pipeline
```
source.Fetch ─▶ Valid() ─▶ privacy filter ─▶ recorder? ─▶ write tx (M5)
```
- **`cmd/poller` chooses the source** from `LIVE_SOURCE`. Nothing else in
  the poller knows which one is running. That's the payoff of designing the
  interface in M5.
- **The filter and the recorder are interfaces too** (`live.Filter`,
  `live.Recorder`). They're nil when unused, so the poller checks for nil
  and skips them.

## Which source we actually run
| Source | Status | Why |
|---|---|---|
| `replay` | Default, CI | Simulated, free, deterministic |
| `adsblol` | **The real source we run** | ODbL, keyless, 500 requests a day |
| `recorded` | Local replay of real data | No quota; recordings never leave your disk |
| `opensky` | **Built, tested against fakes, not run** | Its terms require a written agreement for any automated use |

## Go idioms in M6

### Optional interfaces (`live.Coster`)
Only some sources pay per call. Instead of adding a method that every
source must implement, the poller *asks*:
```go
if c, ok := src.(live.Coster); ok { // a type assertion: "does it also have this method?"
    perPoll = c.CreditsPerPoll(bbox)
}
```
The standard library does the same, for example `io.Copy` checks whether
a reader also has `WriterTo`.

### Decorating an `http.Client` (`RoundTripper`)
An `http.Client` sends every request through its `Transport`, an interface
with one method: `RoundTrip(*http.Request) (*http.Response, error)`.
- **Our metrics:** `poller.Metrics.Transport()` wraps the default transport
  and counts each request by status code. The sources don't know they're
  being counted.
- **OAuth2 works the same way:** the bearer token is added to each request
  just before it's sent.

### OAuth2 client credentials (`opensky`)
- **The token request:** a POST of `client_id` + `client_secret` to the
  token URL returns a token that lasts 30 minutes.
- **Caching:** the source caches the token and renews it about 10 s before
  it expires (`oauth2.Token.Valid()`).
- **Why not the library's own caching:** the builder found that the
  library's caching token source keeps the context it was created with, so
  a hung token server would ignore our fetch timeout.
- **A 401 means the token went bad:** drop it, fetch a new one, retry
  **once**. That's the `if resp.StatusCode == http.StatusUnauthorized`
  block in `opensky.go`.

### Keeping secrets out of logs (`config.Secret`)
`type Secret string` with these methods:
- `String()`: used by `fmt`, prints `[redacted]`
- `LogValue()`: used by `slog`
- `MarshalText()`: used by `encoding/json`. This one was needed because a
  test caught slog's JSON handler dumping the raw value inside a struct.
- `Reveal()`: the only way to get the real value, used once where the
  HTTP request is built

A test checks that the secret never appears in the poller's output.

### Lock-free reads of a changing list (`privacy`)
- **The setup:** a goroutine refreshes the PIA/LADD lists every 30 min,
  while each poll reads them.
- **The swap:** `atomic.Pointer[set]` replaces the whole set in one step.
  Readers get either the old set or the new one, never half of each, and
  never wait on a mutex.
- This is the same idea as the M4 snapshot cache.

### Parsing arrays of mixed types (OpenSky)
- **The problem:** an OpenSky state is a JSON *array*:
  `["4b1805", "SWR123 ", "Switzerland", …]`. Each element can have a
  different type.
- **The fix:** decode into `[]json.RawMessage` and read each index on its
  own. A missing or wrongly typed element counts as null, so the array can
  grow without breaking us.

### Multi-member gzip (`recording`)
- **Format:** each record is appended as its own small gzip "member".
  Concatenated gzip members are still a valid gzip file, and
  `compress/gzip` reads them as one stream.
- **Why:** no rewriting, and a crash loses at most the last record.

## Budgets and pacing
No new pacing logic. M5's rule (spread the credits left over the rest of
the UTC day) covers both sources:
- **OpenSky** reports credits in a header. Our box costs 4 credits a call,
  so 4,000 credits give one poll every ~86 s.
- **adsb.lol** reports nothing, so the source **counts its own requests**.
  - On startup it counts today's `poll_runs` rows, so a restart doesn't
    forget the calls already made.
  - When the budget is spent, it refuses before calling and waits for
    00:00 UTC.

## Privacy
**Opted-out aircraft are dropped before anything is stored**, which is
stricter than adsb.lol, which publishes everything. Three reasons:
- `pia`: the FAA's Privacy ICAO Address programme
- `ladd`: the FAA's Limiting Aircraft Data Displayed programme
- `optout`: your own file, `data/live/optout.txt`

adsb.lol marks PIA and LADD per aircraft (the `dbFlags` bits). OpenSky
doesn't, so for OpenSky the lists come from adsb.lol every 30 min.

## Try it
```sh
# real data around Israel and the eastern Mediterranean, keyless
LIVE_SOURCE=adsblol LIVE_BBOX=31.5,29.5,37.5,34.5 docker compose up -d --no-deps poller
curl localhost:8080/api/v1/live/status
# back to the simulator
docker compose up -d --no-deps poller
```
