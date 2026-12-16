# M1: Static-data importer

**Goal:** fill the database with real airports, airlines, aircraft types and
routes. The importer is a one-shot program: it downloads six public files,
cleans them, loads them in one transaction and exits.

Reading time: about 20 minutes. The behaviour contract is
[docs/specs/importer.md](../specs/importer.md); this doc explains how the
code meets it.

---

## 1. The pipeline

```mermaid
flowchart LR
    dl["download<br/>files.go"] --> sum{"SHA-256 equal to<br/>last succeeded run?"}
    sum -- yes --> skip["import_runs: 6 x skipped<br/>exit 0"]
    sum -- no --> runs["import_runs: 6 x running<br/>(own transaction)"]
    runs --> parse["stream + parse + clean<br/>csvread.go, parse.go"]
    parse --> tx["ONE transaction (load.go):<br/>DELETE, COPY, INSERT ... SELECT,<br/>issues, runs = succeeded"]
    tx -- commit --> ok([exit 0, summary on stdout])
    tx -- error --> rb["ROLLBACK<br/>runs = failed"] --> fail([exit 1])
```

| File | Role |
|---|---|
| [cmd/importer/main.go](../../backend/cmd/importer/main.go) | Flags, config, logger, pool, summary lines |
| [sources.go](../../backend/internal/importer/sources.go) | The six source paths and URLs |
| [files.go](../../backend/internal/importer/files.go) | Download (temp file + rename) and checksums |
| [csvread.go](../../backend/internal/importer/csvread.go) | Streaming CSV reader that keeps the raw line |
| [parse.go](../../backend/internal/importer/parse.go) | Per-source cleaning, matching and dedup rules |
| [load.go](../../backend/internal/importer/load.go) | The transaction and the `import_runs` bookkeeping |
| [run.go](../../backend/internal/importer/run.go) | `Run`: the steps above in order |

**Design split:**
- **Go decides, SQL stores.** Every rule that rejects or changes a row runs in
  plain Go functions. They need no database, so table-driven unit tests cover them.
- **PostGIS does the geometry.** Building the `geography` point and
  computing `distance_km` happen in SQL, exactly as the spec and the
  `static_small` fixture do.

## 2. Streaming with `io.Reader`

```go
func parseRoutes(r io.Reader, ix *routeIndex, c *collector) ([]route, error)
```
- **`io.Reader` is a one-method interface:** `Read(p []byte) (n int, err error)`. Files, HTTP bodies and `strings.Reader` all satisfy it.
- **Parsers take an `io.Reader`, not a file name.** Production passes an `*os.File`; tests pass `strings.NewReader("LY,1,TLV,...")`. There's no temp-file juggling.
- **Streaming:** the reader pulls one line at a time through a `bufio.Reader`. The 12 MB airports file is never in memory as a whole, only the cleaned rows are.
- **Composition:** the same idea appears in `files.go`.
  - `io.Copy(tmp, io.LimitReader(resp.Body, max))` streams a download to disk with a size cap.
  - `io.Copy(sha256.New(), f)` hashes a file, because a hash is an `io.Writer`.

**Why each line goes through its own `csv.Reader`:**
- The spec wants the *raw line* in `raw_row`, but `encoding/csv` only returns parsed fields.
- So `recordReader` reads the line itself, keeps the text, then lets `encoding/csv` parse that one line. This is cheap: `csv.NewReader` reuses a `*bufio.Reader` it's given, so no new 4 KB buffer is allocated per line.
- **OurAirports** quotes strictly, so the reader joins physical lines while a quote is open (multi-line fields).
- **OpenFlights** writes `\"` inside fields, which breaks quote counting. It never spans lines, so it's read strictly line by line, with `LazyQuotes`.

## 3. Errors: `errors.Is`, `errors.As` and custom types

Two kinds of failure must be told apart:
- **A bad row** is rejected and logged, and the import goes on.
- **A bad file or a database error** stops everything.

Both are just `error` values. The difference is the **type** ([issues.go](../../backend/internal/importer/issues.go)):

```go
type RowError struct{ Kind, Detail string }   // reject this row
type FileError struct{ Source string; Err error } // fatal, with context
func (e *FileError) Unwrap() error { return e.Err }
```

The loop in `collector.eachRecord` decides:
```go
var re *RowError
switch {
case err == nil:
case errors.As(err, &re):   // is there a *RowError anywhere in the chain?
    c.rejectRow(source, raw, re)
default:
    return &FileError{Source: source, Err: err}
}
```
- **`errors.As`** walks the wrap chain looking for a value of the target's type, and fills `re` if it finds one. That's like `except RowError as re`, but it's an ordinary `if`.
- **`errors.Is`** compares against a *sentinel value*. Because `FileError` has `Unwrap`, a missing file still matches the standard library's sentinel through the wrapper:
  ```go
  errors.Is(err, fs.ErrNotExist) // true for "openflights/planes.dat: open ...: no such file"
  ```
- **Rule of thumb:** use `Is` for "which error is it?" (sentinels), and `As` for "give me the details" (types with fields).

## 4. One transaction, with `defer tx.Rollback`

```go
tx, err := pool.Begin(ctx)
if err != nil { return err }
defer func() { _ = tx.Rollback(ctx) }()  // every early return rolls back

// ... DELETE, COPY, INSERT ... SELECT, issues, runs ...
return tx.Commit(ctx)
```
- **`defer` runs when the function returns, on every path.** So each of the many `return err` lines inside `load` rolls back without repeating any cleanup code.
- **After `Commit`, `Rollback` is a no-op.** It returns `pgx.ErrTxClosed`, which we ignore. That's what makes the pattern safe.
- **What's inside the transaction:**
  - the data
  - the issues
  - the `UPDATE import_runs SET status = 'succeeded'`
  
  All three commit together or not at all.
- **What's outside:** the `running` rows are inserted *before* the transaction, so they survive a rollback, and `Run` then marks them `failed`. It uses `context.WithoutCancel(ctx)`, so even after Ctrl+C the failure still gets recorded.
- **`DELETE`, not `TRUNCATE`.** `TRUNCATE` takes an exclusive lock and would block API readers. With `DELETE`, readers keep seeing the old rows (MVCC snapshots) until the commit, then see all the new ones at once. "Readers never see a half-imported state" comes from Postgres for free.

A related idiom in `downloadOne`: a **named result** (`(err error)`) lets a deferred function see whether the function failed, and delete the temp file only then.

## 5. Bulk loading with pgx `CopyFrom`

```go
tx.CopyFrom(ctx, pgx.Identifier{"stage_routes"}, cols,
    pgx.CopyFromSlice(len(rows), func(i int) ([]any, error) { ... }))
```
- **`COPY`** is PostgreSQL's bulk protocol. It streams rows in binary with no per-row round trip. About 120,000 rows load in roughly 2 seconds.
- **`CopyFromSlice`** adapts a Go slice to pgx's `CopyFromSource` interface. A `nil` `*string` becomes SQL `NULL`.
- **TEMP staging tables** are used when SQL still has work to do:
  - Airports are staged with plain `lat`/`lon` columns, then `INSERT ... SELECT ST_SetSRID(ST_MakePoint(lon, lat), 4326)::geography`.
  - Routes are staged with matched airport ids, then joined to `airports` so that `ST_Distance(s.location, d.location) / 1000.0` fills `distance_km`.
  - `ON COMMIT DROP` removes the staging tables when the transaction ends.
- Tables that need no SQL work (countries, airlines, aircraft types, issues) are copied directly.
- **Counts are checked.** If `COPY` or `INSERT` touched a different number of rows than expected, that's an error, which means a rollback.

## 6. Docker

- The backend image now contains `/importer` next to `/api` and `/migrate`.
- **`importer` service:** runs after `migrate`, downloads into the `importdata` volume, and exits.
  - On the next `docker compose up` it re-downloads, sees the same checksums, and skips.
  - The `api` doesn't wait for it, so the API starts even if the upstream sites are down.
- **Distroless has no shell, so there's no `mkdir` at runtime.** Instead:
  - the build stage creates `/out/data`
  - the runtime stage copies it with `COPY --chown=nonroot:nonroot`
  - a fresh named volume copies the ownership of the directory it's mounted over, so the nonroot user can write there

## 7. Tests

| Test | Kind | What it proves |
|---|---|---|
| `TestRecordReader` | unit | CRLF, BOM, blank lines, multi-line quotes, `\"`, bad UTF-8 |
| `TestParseAirports`, `TestParseAirlines`, `TestParseRoutes`, ... | unit, table-driven | Every per-source rule and every issue kind |
| `TestDedupeAirportIATA` | unit | The winner order: scheduled, then type, then lowest id |
| `TestDownload*`, `TestChecksumsMissingFile` | unit (`httptest`) | Overwrite, no half-written file on HTTP errors, `fs.ErrNotExist` |
| `TestImportBase` | integration | Counts per source and per issue kind, field values, `distance_km` |
| `TestRunLifecycle` | integration | Skip; rollback on failure (`runs = failed`, old data intact); parse failure; full replace |
| `TestDownloadThenImport` | integration | Download mode end to end |

- **Test data:** [testdata/base](../../backend/internal/importer/testdata/base) is about 50 hand-written lines in which every issue kind appears at least once.
- **Forcing a failure:** the rollback test uses an unexported `beforeCommit` hook. It fails *after* every row was written, so the test proves that nothing leaks out.

## 8. Real data (16 Dec 2026)

| Source | Loaded | Rejected |
|---|---:|---:|
| ourairports/countries.csv | 249 | 0 |
| ourairports/airports.csv | 49,344 | 0 |
| openflights/airlines.dat | 6,161 | 0 |
| openflights/routes.dat | 65,726 | 1,937 |
| openflights/planes.dat | 246 | 0 |
| openflights/countries.dat | 261 | 0 |

**Issues by kind:**
- `unmatched_airport` 1457: routes to airports that OurAirports closed or recoded since 2014.
- `unmatched_airline` 479: exactly the routes whose airline id is `\N`. Their 21 airline codes don't exist in `airlines.dat` at all.
- `unmapped_country` 239
- `duplicate_aircraft_iata` 14
- `same_airport` 1
- **Zero** `duplicate_iata`, `invalid_location`, `unknown_country` and `invalid_row`: OurAirports is clean today, but the rules stay for future files.

The second run was skipped and exited 0.

## Questions to test yourself
1. `Run` writes the `running` rows *outside* the transaction but sets `succeeded` *inside* it. What would go wrong with each of the two other placements?
2. Why does `parseRoutes` return `*RowError` values instead of appending issues itself, and what breaks if `FileError` loses its `Unwrap` method?
3. Why stage routes in a TEMP table instead of computing `distance_km` in Go with the haversine formula?
