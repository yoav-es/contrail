# M8: polish, explained

**What M8 adds:** no new features. The project gets documents a stranger
can read cold, screenshots taken by a script, dashboards whose colours mean
something, and the one piece of HTTP caching that was left simple: a full
`If-None-Match` matcher.

**Read alongside:**
- [the report](../reports/M8-report.md)
- [ARCHITECTURE.md](../ARCHITECTURE.md), [DECISIONS.md](../DECISIONS.md)
  and the [README](../../README.md)
- the code in `backend/internal/httpcache/etag.go`,
  `scripts/screenshots/` and `observability/grafana/gen_dashboards.py`

## The three documents, and who reads which
| Document | Reader | Question it answers |
|---|---|---|
| README | someone deciding in two minutes | What is it, does it work, can I run it? |
| ARCHITECTURE | a reviewer or a new developer | How do the parts fit, and what happens when one fails? |
| DECISIONS | a reviewer judging the reasoning | Why this, what else was considered, and what did it cost? |

- **Each claim is checkable.** Numbers in the docs (the buffer of 4, the
  10 s `Retry-After`, the 60 s poll, the 48 h retention) are the values in
  the code. An independent reviewer checked about 25 of them against the
  code; the one wrong claim (the metrics ports were said to be published)
  is fixed.
- **A decision record states its cost.** "Collect everything, view a part"
  says it triples the disk use. A record without a downside reads as
  advocacy, not engineering.

## `If-None-Match`: the weak comparison (RFC 9110)
Until now `Matches` accepted an exact tag or `*`. A browser sends one tag,
so that worked, but a proxy may send a list (`"a", "b"`) or weaken a tag to
`W/"a"`, and then the client lost its 304.

**The rules:**
- An empty header never matches; `*` alone matches anything.
- Any entry of the list may match.
- A `W/` prefix is ignored on both sides. That is what "weak comparison"
  means, and it is the comparison RFC 9110 prescribes for `If-None-Match`.
- A malformed entry is skipped, not an error: a bad header must never turn
  into a 500.

### Go idioms in the matcher

**Scanning instead of splitting.** `strings.Split(h, ",")` would break
`"a,b"`, which is one legal tag with a comma inside its quotes. So
`nextTag` reads one entry at a time and returns what is left:
```go
for h != "" {
    tag, rest, ok := nextTag(h)
    if ok && tag == want {
        return true
    }
    h = rest
}
```
- **Several return values instead of an exception.** `nextTag` returns
  `(tag, rest, ok)`: the entry, the remainder and whether the entry was
  well formed. The caller skips a bad entry and carries on. This is the
  same idea as `value, err`, used for a result that is not an error.
- **Named results** (`func nextTag(s string) (tag, rest string, ok bool)`)
  document what each value is, right in the signature.
- **Slicing doesn't copy.** `s[i+1:]` is a view of the same bytes, so the
  scan allocates nothing however long the header is.

**A closure for a repeated exit.** `skip := func() (string, string, bool)
{ ... }` captures `s` and is used by both "malformed" branches. In Go a
small local function is often clearer than a `goto` or a duplicated block.

### The tests
- **A table test** (`TestMatches`) lists header, tag and the expected
  result, one case per rule: lists, `W/` on either side, tabs, a trailing
  comma, junk after a tag, `*` inside a list (not a wildcard there).
- `TestMatchesCommaInsideTag` is the case that rules out splitting on
  commas.
- `TestHTTPCachingETagLists` (e2e) sends the lists through the real server.

## Screenshots by script
`scripts/screenshots/run.sh` runs `shoot.mjs` in the official Playwright
Docker image against the running stack.
- **Nothing installed on the host,** and the browser version is pinned:
  the image tag and the npm `playwright` version must match.
- **WebGL on the CPU.** Chromium runs with SwiftShader (`--use-angle=swiftshader`),
  a software renderer, so the globe draws without touching the GPU.
- **`host.docker.internal`** lets the container reach the stack's ports on
  the host (`--add-host=...:host-gateway` on Linux).
- **Wait for the state, not for a time.** Each shot waits for a sign that
  the page is ready: the aircraft count for Live, "Track:" after clicking a
  plane, the panel grid for Grafana. A fixed sleep is either too long or
  sometimes too short.

## Dashboards with meaningful colours
Grafana colours a stat red from 80 by default, whatever the unit, so the
6,000-aircraft count was red. `gen_dashboards.py` now sets thresholds on
purpose:
- counts are green;
- only measures with a limit turn red: staleness from 180 s (three missed
  polls), the 5xx and k6 failure rates from 1%, and cache rebuild errors
  from 1.

Series with a meaning keep their colour: in "Polls by outcome" `ok` is
green, `rate_limited` orange and `error` red. That panel is no longer
stacked. Each poll has one outcome, so stacking added nothing, and the
zero-valued series drawn on top hid the real one.
