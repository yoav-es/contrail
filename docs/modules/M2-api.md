# M2: Static read API

**Goal:** serve every static endpoint in [api/openapi.yaml](../../api/openapi.yaml):
countries, airport search, nearby, detail and destinations, and airline
search, detail and network. Behaviour follows
[docs/specs/api-static.md](../specs/api-static.md).

Reading time: about 20 minutes. Read the files in the order of the sections below.

---

## 1. How a request flows

```mermaid
flowchart LR
    C([Client]) --> MW["middleware<br/>recover, log"]
    MW --> MUX["ServeMux<br/>GET /api/v1/airports/{code}"]
    MUX --> H["handler<br/>parse + validate params"]
    H -->|400 on bad input| E
    H --> S["service<br/>airports.Service"]
    S --> Q["store.Queries<br/>(sqlc-generated)"]
    Q --> DB[(PostGIS)]
    S -->|model.Airport or error| H
    H --> E["serve(): JSON 200,<br/>or map error to 400/404/500"]
    E --> C
```

- **Handler:** turns strings into typed values, rejects bad ones, calls one
  service method. No SQL here.
- **Service:** knows the domain: which query to run, how sort keys become
  cursors, how rows become response objects. No HTTP here.
- **Store:** plain SQL in `.sql` files; sqlc generates the Go.

## 2. Package layout (`backend/internal/`)

| Package | Role |
|---|---|
| `store/queries/*.sql` | The SQL: `airports.sql`, `airlines.sql`, `countries.sql` |
| `store` | sqlc-generated Go for those queries (never edit by hand) |
| `model` | Response types (JSON shapes from the OpenAPI) and small conversions |
| `cursor` | Opaque pagination cursors |
| `airports`, `airlines`, `countries` | One thin service per area |
| `httpapi` | Routes, parameter parsing, error mapping, middleware |
| `app` | Wiring: pool → queries → services → handler |

- `cmd/api` calls `app.NewHandler(pool, log)`. The integration tests call the
  same function, so they test the real wiring.
- `/airports/{code}/routes` lives in `airports` and `/airlines/{id}/routes` in
  `airlines`. The `routes` package from the plan is left for M4 (connections).

## 3. SQL and sqlc

**Writing queries** ([airports.sql](../../backend/internal/store/queries/airports.sql)):
```sql
-- name: FindAirportByCode :one
SELECT a.id, ..., ST_Y(a.location::geometry)::float8 AS lat, ...
WHERE (length(@code::text) = 3 AND a.iata = upper(@code::text)::bpchar) OR ...
```
- `-- name: X :one` / `:many` tells sqlc to make a method `X` returning one row or a slice.
- `@code` becomes a named Go parameter. `sqlc.narg('country')` makes a
  *nullable* one, for optional filters.
- **Casts are for sqlc as much as for Postgres.** sqlc doesn't know PostGIS
  functions, so `ST_Y(...)` alone would come out as `interface{}`. `::float8`
  makes it `float64`.
- `location` is `geography`. `ST_Y`/`ST_X` need `geometry`, hence `location::geometry`.

**What sqlc gives you** (`store/airports.sql.go`):
```go
type FindAirportByCodeRow struct {
    Iata        pgtype.Text // nullable column
    ElevationFt pgtype.Int4
    Lat         float64
    ...
}
func (q *Queries) FindAirportByCode(ctx context.Context, code string) (FindAirportByCodeRow, error)
```
- **`pgtype` nullables:** a SQL `NULL` can't live in a Go `string`, so nullable
  columns become `pgtype.Text{String, Valid}`. `Valid == false` means NULL.
- `model.Text(t)` turns that into a `*string`: `nil` for NULL.
- A `:one` query that finds nothing returns `pgx.ErrNoRows`. The service
  checks for it with `errors.Is` and turns it into `model.ErrNotFound`.

**Two sqlc quirks we hit:**
- `-@param` (a minus sign straight before a parameter) silently lost the
  parameter. The fix: the query computes `neg_routes` itself and the cursor
  stores the negated value.
- `sqlc.narg('x')::bpchar` came out as `interface{}`. `CAST(sqlc.narg('x')::text AS bpchar)`
  keeps the Go type `pgtype.Text` and still compares against the `char(2)`
  column, so its index stays usable.

## 4. Search and keyset pagination

**Search** (`?q=`):
- Exact code matches first: IATA, ICAO or ident equal to `upper(q)`.
- Then fuzzy matches: `name % q` (pg_trgm: similarity ≥ 0.3) or
  `name ILIKE '%q%'`. Both operators can use the trigram GIN indexes.
- `q` goes into `ILIKE` with `%`, `_` and `\` escaped (`model.ContainsPattern`),
  so a user typing `50%` searches for those characters.

**Keyset pagination**, instead of `OFFSET`:
```sql
WITH keyed AS (SELECT ..., type_rank, name, id FROM airports WHERE <filters>)
SELECT ... FROM keyed
WHERE NOT @after OR (type_rank, name, id) > (@after_rank, @after_name, @after_id)
ORDER BY type_rank, name, id
LIMIT @row_limit;   -- page size + 1
```
- The cursor holds the last row's **sort key**, and the next page asks for
  rows strictly *after* it. With `OFFSET 50`, a row inserted on page 1 would
  push a row from page 1 onto page 2 and show it twice. Keyset can't.
- **Row comparison** `(a, b, c) > (x, y, z)` compares like a dictionary:
  first `a`, then `b` on a tie, and so on.
- **The id at the end** makes the order total: two airports with the same
  name still have a fixed order, so nothing is skipped or repeated.
- **Descending parts are negated** (`neg_score`, `neg_routes`), so the whole
  tuple sorts ascending and one `>` works.
- **Asking for limit+1 rows** shows whether a next page exists without a
  second `count(*)` query. `model.Paginate` cuts the extra row and builds
  `next_cursor` from the last row it keeps.

**The cursor itself** ([cursor.go](../../backend/internal/cursor/cursor.go)):
- `base64url( {"k": "airports.search", "v": {sort key}} + 8-byte checksum )`.
- The **kind** `k` rejects a cursor from another list or sort mode, e.g. a
  browse cursor sent with `q`. The **checksum** turns a tampered cursor into
  a 400. It isn't a security feature; it just makes errors clean.
- **Floats round-trip exactly.** Similarity is a float4 widened to float8, and
  Go's JSON writes the shortest decimal that parses back to the same bits. If
  it didn't, `neg_score > cursor_score` could skip or repeat a row.
- **Generics:** `cursor.Encode[T]` and `cursor.Decode[T]` work for any key
  struct, and `model.Page[T]` / `model.Paginate[R, T]` for any row and item
  type. You get one implementation that is type-checked for every list.

## 5. Response structs: null vs omitted

([model.go](../../backend/internal/model/model.go))
```go
type AirportSummary struct {
    IATA     *string  `json:"iata"`      // nil → "iata": null
    Location Location `json:"location"`
}
type NearbyAirport struct {
    AirportSummary                        // embedded: fields are flattened
    DistanceKm float64 `json:"distance_km"`
}
```
- **Pointers without `omitempty`:** the spec says nullable fields are always
  present. A `nil` pointer encodes as `null`, and the key stays. With
  `omitempty` the key would vanish.
- **Empty slices, not nil:** a nil slice encodes as `null`, an empty one as
  `[]`. Lists are built with `make([]T, 0, n)`, and `model.Strings` fixes up
  `equipment`. sqlc's `emit_empty_slices` does the same for query results.
- **Embedding** a struct makes `encoding/json` write its fields at the top
  level. That's exactly OpenAPI's `allOf` (`Airport` = `AirportSummary` + more).
- **Rounding** happens once, in `model`: coordinates to 6 decimals, distances to 1.

## 6. Interfaces at the consumer

Every layer declares only what it needs from the layer below:
```go
// in airports: what the service needs from the database
type Store interface {
    FindAirportByCode(ctx context.Context, code string) (store.FindAirportByCodeRow, error)
    ...
}
// in httpapi: what the handlers need from the service
type AirportService interface {
    Get(ctx context.Context, code string) (model.Airport, error)
    ...
}
```
- `*store.Queries` satisfies `airports.Store` and `airlines.Store` at the same
  time. `*airports.Service` satisfies `httpapi.AirportService`. None of them
  mentions the interface.
- **Payoff in tests:** [handlers_test.go](../../backend/internal/httpapi/handlers_test.go)
  uses 20-line fakes to check parameter parsing and error mapping without a
  database.

## 7. Errors become HTTP statuses in one place

([errors.go](../../backend/internal/httpapi/errors.go))
```go
type endpoint func(r *http.Request) (any, error)   // every data handler

switch {
case errors.As(err, &pe):                  // *paramError → 400
case errors.Is(err, cursor.ErrInvalid):    // → 400
case errors.Is(err, model.ErrNotFound):    // → 404
default:                                   // log it, → 500 "internal error"
}
```
- Handlers **return** errors and never write error responses. `serve()`
  writes JSON on success and calls `writeError` on failure.
- Services wrap sentinel errors: `fmt.Errorf("airport %q %w", code, model.ErrNotFound)`
  reads `airport "XYZ" not found`. `errors.Is` sees through the wrapping, so
  services stay HTTP-free.
- `errors.As` finds a typed error (`*paramError`) and fills a variable with
  it, so the 400 detail can name the parameter: `limit: must be an integer from 1 to 200, got "0"`.
- A 500 never leaks the real error to the client; it only goes to the log.

## 8. Context per request

- Every service and query takes `r.Context()`. If the client disconnects,
  the context is cancelled and pgx abandons the query instead of finishing
  work nobody will read.
- `writeError` recognises that case (`context.Canceled`) and just logs it.

## 9. Routing details

- Go 1.22 patterns: `GET /api/v1/airports/{code}`, read with `r.PathValue("code")`.
- **The more specific pattern wins**, so `/airports/nearby` never reaches
  `/airports/{code}`.
- `GET /` catches unknown paths and returns a problem+json 404. It is `GET /`
  and not `/` on purpose: a `POST` to a known path still gets 405.
- An airport code that can't be one (not 3–10 of `A-Z 0-9 -`) is a 404 with
  no database call, like any unknown code.

## 10. Tests

| Kind | Where | What |
|---|---|---|
| Table-driven unit | `httpapi/params_test.go`, `cursor/cursor_test.go`, `model/convert_test.go` | Every parser's edge cases; cursor round-trip and tamper rejection; rounding; `Paginate` |
| Handler unit | `httpapi/handlers_test.go` | Params reach the service; error → status; validation before any DB call |
| Integration | `app/api_test.go` | The full stack against the `static_small` fixture |

- **One container for the whole package.** `TestAPI` starts PostGIS once and
  runs everything as subtests. `t.Cleanup` removes the container when
  `TestAPI` ends, which is after all its subtests. (A `sync.Once` helper
  would tie the container to whichever test happened to run first.)
- **Every fixture example in the spec has a subtest**, e.g. TLV's stats
  (10/8/7/5), the TLV destination order, nearby distances 3.7 and 20.1 km.
- **Pagination completeness:** for many filters and page sizes (1, 2, 3, 7,
  …), `collect` follows `next_cursor` to the end and checks that the pages
  join up to exactly the one-page result: same rows, same order, no duplicates.
- **Raw JSON checks** decode into `map[string]any` to prove that keys are
  present with `null` and lists are `[]`, which typed decoding can't show.

## Questions to test yourself
1. Why must every keyset sort key end with the id, and what would go wrong
   with `ORDER BY name` alone?
2. `AirportSummary.IATA` is `*string` without `omitempty`. What would the
   JSON look like for Herzliya with `omitempty`, and why would the spec reject it?
3. `airports.Service` never imports `net/http`, yet an unknown code ends up
   as a 404. Trace how the error travels and which function picks the status.
