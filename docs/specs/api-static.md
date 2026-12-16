# Spec: static API behaviour (M2)

`api/openapi.yaml` defines the shapes. This file pins down the **behaviour**
the schema can't express. The implementation and the black-box tests are
both written from this file plus the OpenAPI spec. Examples use the
`static_small` fixture (`backend/internal/testdb/fixtures/static_small.sql`).

## General
- Base path `/api/v1`. Responses are `application/json`. Errors are
  `application/problem+json` with `type`, `title`, `status` and `detail`.
- **Invalid query values give 400.** Examples:
  - `limit=0`, `limit=201`, `limit=abc`
  - `lat=91`, `radius_km=0`, `radius_km=1001`
  - an unknown `type` value
  - `country=isr` (it must match `^[A-Z]{2}$`)
  - a malformed or tampered `cursor`
  - `direction=sideways`
- Unknown query parameters are ignored.
- **Not found gives 404:** an unknown airport code, or an unknown airline id.
  A non-numeric or ≤ 0 airline id gives 400.
- **Response format:**
  - Numbers are JSON numbers.
  - Coordinates are rounded to 6 decimals, `distance_km` to 1 decimal.
  - Nullable fields are present with the value `null`, never omitted.
  - Empty lists are `[]`, never `null`.

## Pagination (`/airports`, `/airlines`)
- `limit` defaults to 50, with a maximum of 200.
- **The cursor is opaque** (e.g. base64-encoded JSON of the last row's sort
  key). Clients must not parse it.
- **Keyset pagination:** each page continues strictly after the cursor's sort
  key. The ordering must be deterministic, so always end it with a unique
  tie-breaker (the id).
- **Paging is complete:** following `next_cursor` to the end returns every
  matching row exactly once. The last page has `next_cursor: null`, and an
  empty result is `{"items": [], "next_cursor": null}`.
- A cursor carries no filters. Clients repeat the same filters on every page.

## Airport codes (`/airports/{code}...`)
- Case-insensitive: `tlv`, `TLV` and `Tlv` are the same.
- **Lookup order:**
  1. if the code is 3 characters, match `iata`
  2. otherwise, or if there's no match, match `ident`
  3. then match `icao`
- For example, `LLBG` resolves to ident `LLBG`, and `LLHZ` works even
  though that airport has no IATA code.

## `GET /countries`
- Countries that have at least one airport, ordered by `name`.
- With the fixture: 7 countries.

## `GET /airports`
- **Filters:**
  - `country`: exact match.
  - `type`: repeatable, any-of.
  - `has_routes=true`: only airports with at least one route in either
    direction. `has_routes=false`: only airports with none.
- **Without `q`:** ordered by type rank (large, medium, small, seaplane),
  then `name`, then id.
- **With `q`** (trimmed; 1–100 characters):
  1. **Exact matches first:** airports whose IATA, ICAO or ident equals `q`
     case-insensitively.
  2. **Then fuzzy matches:** name or municipality with trigram similarity
     ≥ 0.3 (`pg_trgm`'s `similarity` / `%` operator), or containing `q`
     case-insensitively.
  3. **Order:** exact matches first, then by descending
     `greatest(similarity(name, q), similarity(municipality, q))`, then id.
- Fixture examples:
  - `q=tlv`: first item `TLV`
  - `q=london`: LHR and LGW, both matched by municipality
  - `q=gurion`: TLV

## `GET /airports/nearby`
- Uses `ST_DWithin` on the geography column. Results are ordered by distance
  ascending, then id.
- `radius_km` defaults to 100, and `limit` to 20.
- `distance_km` is measured from the given point.
- Fixture example: `lat=32.0&lon=34.85&radius_km=50` returns exactly TLV
  (3.7 km) and Herzliya (LLHZ, 20.1 km), in that order.

## `GET /airports/{code}`
- Full detail, including `country` (an object) and `stats`.
- `stats` with the fixture, for TLV:
  - `routes_out` = 10 route rows leaving TLV
  - `destinations` = 7 distinct (LHR, JFK, CDG, ETM, FRA, IST, DXB)
  - `airlines` = 5 distinct with a route leaving (LY, BA, LH, EK, Unknown Charter)
  - `routes_in` = 8

## `GET /airports/{code}/routes`
- **Grouping:** one item per *other* airport. With `direction=out` (the
  default) it's the destination; with `in` it's the origin.
- **Airlines:** each item's `airlines` holds one entry per route row, ordered
  by airline name.
- **Order:** by number of airlines (descending), then `distance_km`
  (ascending), then the other airport's ident.
- Fixture example: TLV with `direction=out` has 7 items, in this order:
  ETM, FRA, LHR (2 airlines each, nearest first), then IST, DXB, CDG, JFK
  (1 airline each, nearest first).
  - ETM: El Al and Unknown Charter.
  - FRA: El Al (`codeshare: true`) and Lufthansa.
  - LHR: British Airways and El Al.
  - IST: El Al only; it is a one-way route.
  - Distances (1 decimal): ETM 253.9, FRA 2955.4, LHR 3593.1.
- An airport with no routes, e.g. LLHZ, returns `items: []`.

## `GET /airlines`
- **Filters:** `country` (exact), and `active` (true or false; omitted means
  both).
- **Without `q`:** ordered by number of routes (descending), then `name`,
  then id.
- **With `q`:**
  1. exact `iata` or `icao` matches first (case-insensitive)
  2. then fuzzy `name` matches (trigram similarity ≥ 0.3, or contains `q`)
  3. ordered by similarity descending, then id
- Fixture example: `q=ly` returns El Al first.
- Fixture order without `q`: El Al (10 routes), British Airways (7),
  Lufthansa (6), Emirates (4), Unknown Charter (1), Sun d'Or (0).

## `GET /airlines/{id}`
- `country` is the full country object, or `null`. Fixture airline 6 has
  `country: null` and `country_code: null`.
- `stats.routes` counts the airline's route rows.
- `stats.airports` counts distinct airports served, as origin or destination.
- `stats.countries` counts distinct countries of those airports.
- Fixture example, El Al (id 1): 10 routes, 7 airports (TLV, LHR, JFK, CDG,
  ETM, FRA, IST) and 6 countries.

## `GET /airlines/{id}/routes`
- Every route row of the airline, as `Route` objects.
- Ordered by the origin's IATA (falling back to ident), then the
  destination's, then id.
- An inactive airline with no routes (fixture id 5) returns `items: []`.
