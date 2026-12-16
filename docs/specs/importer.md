# Spec: static-data importer (M1)

The **behaviour contract** for `cmd/importer`. The implementation and the
black-box tests are both written from this file. The database schema is
migration `00002_static_schema.sql`.

## Command line

```
importer [-data-dir DIR] [-offline]
```

| Flag / env | Meaning |
|---|---|
| `DATABASE_URL` (env, required) | PostgreSQL connection string |
| `-data-dir DIR` | Where source files live. Default `./data` |
| `-offline` | Don't download; read the files already in `DIR`. A missing file is an error. |

Without `-offline`, the importer downloads every source into `DIR` first,
overwriting the files there, then imports them.

**Exit codes:** `0` on success, including a skipped run. Non-zero on any
error: download, parse, a missing file, or the database. Rejected *rows* are
not errors; they are logged to `import_issues`.

## Source files (paths relative to DIR)

| Path | URL |
|---|---|
| `ourairports/countries.csv` | https://davidmegginson.github.io/ourairports-data/countries.csv |
| `ourairports/airports.csv` | https://davidmegginson.github.io/ourairports-data/airports.csv |
| `openflights/airlines.dat` | https://raw.githubusercontent.com/jpatokal/openflights/master/data/airlines.dat |
| `openflights/routes.dat` | https://raw.githubusercontent.com/jpatokal/openflights/master/data/routes.dat |
| `openflights/planes.dat` | https://raw.githubusercontent.com/jpatokal/openflights/master/data/planes.dat |
| `openflights/countries.dat` | https://raw.githubusercontent.com/jpatokal/openflights/master/data/countries.dat |

- **OurAirports files** are CSV with a header row.
- **OpenFlights files** are CSV *without* a header. Their null marker is `\N`.
  Column orders:
  - `airlines.dat`: id, name, alias, iata, icao, callsign, country name, active (`Y`/`N`)
  - `routes.dat`: airline code, airline id, src code, src id, dst code, dst id, codeshare (`Y` or empty), stops, equipment (space-separated)
  - `planes.dat`: name, iata, icao
  - `countries.dat`: name, iso_code, dafif_code

## Run semantics

1. **Checksums:** compute the SHA-256 of every file. If **every** file's
   checksum equals that source's checksum in the latest `succeeded` run, the
   run is **skipped**:
   - insert one `import_runs` row per source with `status='skipped'`
   - change no data
   - exit 0
2. **Otherwise**, load everything in **one transaction**:
   - Delete all rows from `routes`, `aircraft_types`, `airlines`, `airports`
     and `countries`, then reload them.
   - Readers never see a half-imported state.
   - If anything fails, roll back completely and exit non-zero. The
     `import_runs` rows written for that attempt end as `failed`; write them
     outside the data transaction, so they survive the rollback.
3. **Bookkeeping:**
   - one `import_runs` row per source file per run, with `source` equal to
     the relative path above (e.g. `ourairports/airports.csv`)
   - `rows_loaded`, `rows_rejected`, and `status`
     (`running` → `succeeded` | `failed` | `skipped`)
4. **Re-running is safe:** a second run on the same files is skipped. A run
   on files that changed fully replaces the data.

## Per-source rules

**Countries** (`ourairports/countries.csv`): every row becomes a country (`code`, `name`, `continent`).

**Airports** (`ourairports/airports.csv`)
- Keep only these `type`s: `large_airport`, `medium_airport`,
  `small_airport`, `seaplane_base`. Other types are silently dropped. They
  are not issues, and they don't count as rejected.
- `location` = point(`longitude_deg`, `latitude_deg`), SRID 4326.
- `iata` = `iata_code`, and `icao` = `icao_code`. An empty value becomes NULL;
  values are uppercased.
- `scheduled_service` = `yes` → true; anything else → false.
- `region_code` = `iso_region`, `municipality` = `municipality`, and an empty
  value becomes NULL.
- **Unknown country:** if `iso_country` isn't in the countries table, reject
  the row (issue `unknown_country`).
- **Bad coordinates:** if either coordinate is missing or out of range,
  reject the row (issue `invalid_location`).
- **Duplicate IATA:** when several kept airports share an IATA code, exactly
  one keeps it. The winner is chosen in this order:
  1. `scheduled_service` = true
  2. type rank: large > medium > small > seaplane
  3. the lowest `id`

  The others keep their row, but with `iata = NULL`, and each logs an issue
  `duplicate_iata`.

**Aircraft types** (`openflights/planes.dat`)
- `\N` or empty → NULL.
- A duplicate non-null `iata` keeps the first row; later ones get
  `iata = NULL` (issue `duplicate_aircraft_iata`).

**Airlines** (`openflights/airlines.dat`)
- **Skip** rows with id ≤ 0 (OpenFlights' "Unknown" placeholder). This is
  not an issue.
- **Placeholder values:** `\N`, empty, `-` and `N/A` become NULL for `alias`,
  `iata`, `icao` and `callsign`.
- **Code lengths:** `iata` must be 2 characters and `icao` 3, after trimming
  and uppercasing. Anything else becomes NULL.
- **Country:**
  1. Map the country *name* to an ISO code through `openflights/countries.dat`
     (case-insensitive, trimmed).
  2. If that ISO code exists in `countries`, use it.
  3. Otherwise `country_code = NULL`, with issue `unmapped_country`. The
     airline is still loaded.
- `active` = `Y` → true; anything else → false.

**Routes** (`openflights/routes.dat`)
- **Airline:** use `airline id` when it isn't `\N` and exists. Otherwise
  match `airline code` against airlines' `iata` (2 characters) or `icao`
  (3 characters), and only when exactly one airline matches. No match:
  reject (issue `unmatched_airline`).
- **Airports:** match each code against `airports.iata` (3 characters) or
  `airports.icao` (4 characters). The OpenFlights airport ids are **not**
  used, because they are a different id space. Either end unmatched: reject
  (issue `unmatched_airport`, with the code in `detail`).
- **Same airport:** if source = destination after matching, reject (issue
  `same_airport`).
- **Duplicates:** if (airline, src, dst) was already loaded, keep the first
  and reject the later one (issue `duplicate_route`).
- **Fields:**
  - `codeshare` = `Y` → true; anything else → false.
  - `stops` = an integer ≥ 0. Invalid: reject (issue `invalid_row`).
  - `equipment` = split on whitespace into `text[]`, possibly empty.
- `distance_km = ST_Distance(src.location, dst.location) / 1000.0`, computed
  in PostGIS. This is exactly how the `static_small` fixture computes it.

**Any row that can't be parsed** (wrong column count, bad number) is
rejected with issue `invalid_row`, and the raw line goes in `raw_row`.

## Output

On success, print one summary line per source to stdout:
```
importer: ourairports/airports.csv loaded=NNNNN rejected=NN
```
Log through `log/slog` (JSON) to stderr.

## Clarifications (decided during M1 integration)

The importer agent and the tester each reported gaps in this spec. These
rules are now part of the contract:

1. **Field mapping:** airports copy `ident`, `name` and `elevation_ft`. An
   empty elevation becomes NULL; a non-integer elevation gives `invalid_row`.
2. **Countries:** a row whose continent isn't one of
   `AF AN AS EU NA OC SA`, whose code isn't 2 characters, or whose name is
   missing, is rejected as `invalid_row`. Airports in that country are then
   rejected as `unknown_country`.
3. **Coordinates:** a value that isn't a number gives `invalid_row`. A
   missing, out-of-range or NaN value gives `invalid_location`.
4. **Codes:** a code longer than its column (`char(n)`) becomes NULL. An
   ICAO code shared by several airports counts as not matching, like the
   "exactly one" rule for airline codes.
5. **Duplicates:** a duplicate airport id, airport ident or airline id gives
   `invalid_row`; the first row wins.
6. **Rejected vs. issue:**
   - `rows_rejected` counts the rows **not loaded**. Each rejected row has
     exactly one issue.
   - Rows that load but log an issue (`duplicate_iata`, `unmapped_country`,
     `duplicate_aircraft_iata`) don't count as rejected.
   - When both ends of a route are unmatched, one `unmatched_airport` issue
     names both codes.
7. **Route checks** apply in this order, and the first failing rule decides
   the issue kind:
   1. `invalid_row` (columns, stops)
   2. `unmatched_airline`
   3. `unmatched_airport`
   4. `same_airport`
   5. `duplicate_route`
8. **Duplicate IATA codes** are decided only among airports that are kept
   (after the country and location checks).
9. **Equipment** of `\N` becomes an empty array. An airline whose country
   name is `\N` gets `country_code = NULL`, with issue `unmapped_country`.
10. **`openflights/countries.dat`:** its `rows_loaded` counts the mapping
    rows read; nothing is stored from it.
11. **Skipped runs** still print the summary lines, with
    `loaded=0 rejected=0`.
12. **Failed runs:** issues from a failed attempt are rolled back with the
    data. Any `import_runs` rows already written for the attempt end as
    `failed`.
