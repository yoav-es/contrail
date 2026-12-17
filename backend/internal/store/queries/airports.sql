-- Airport search, nearby lookup, detail and destinations.
--
-- Coordinates: location is geography(Point, 4326). ST_Y/ST_X need geometry,
-- so we cast; the ::float8 casts tell sqlc the Go type (it does not know
-- PostGIS functions).
--
-- Keyset pagination: each list query computes its sort key in a CTE, then
-- keeps only rows strictly after the cursor's key with a row comparison
-- (a, b, c) > (x, y, z). Every sort key ends with the unique id, so the
-- order is total and no row is skipped or repeated. Descending parts are
-- negated so the whole tuple sorts ascending. The service asks for one
-- row more than the page size to learn whether another page exists.

-- name: ListAirports :many
-- Browse (no q): type rank (large first), then name, then id.
WITH keyed AS (
    SELECT a.id, a.ident, a.iata, a.name, a.type, a.municipality, a.country_code,
           ST_Y(a.location::geometry)::float8 AS lat,
           ST_X(a.location::geometry)::float8 AS lon,
           (CASE a.type
                WHEN 'large_airport'  THEN 1
                WHEN 'medium_airport' THEN 2
                WHEN 'small_airport'  THEN 3
                ELSE 4
            END)::int4 AS type_rank
    FROM airports a
    WHERE (sqlc.narg('country')::text IS NULL OR a.country_code = CAST(sqlc.narg('country')::text AS bpchar))
      AND (cardinality(@types::text[]) = 0 OR a.type = ANY (@types::text[]))
      AND (sqlc.narg('has_routes')::bool IS NULL
           OR sqlc.narg('has_routes')::bool = (
                  EXISTS (SELECT 1 FROM routes r WHERE r.src_airport_id = a.id)
               OR EXISTS (SELECT 1 FROM routes r WHERE r.dst_airport_id = a.id)))
)
SELECT k.id, k.ident, k.iata, k.name, k.type, k.municipality, k.country_code,
       k.lat, k.lon, k.type_rank
FROM keyed k
WHERE NOT @after::bool
   OR (k.type_rank, k.name, k.id) > (@after_rank::int4, @after_name::text, @after_id::int8)
ORDER BY k.type_rank, k.name, k.id
LIMIT @row_limit::int4;

-- name: SearchAirports :many
-- Search (q): exact IATA/ICAO/ident matches first, then fuzzy matches on
-- name or municipality (trigram similarity >= pg_trgm.similarity_threshold,
-- default 0.3, via the indexable % operator; or a case-insensitive
-- substring via ILIKE). Best similarity first, then id.
-- @pattern is '%' || q || '%' with LIKE wildcards escaped by the caller.
WITH keyed AS (
    SELECT a.id, a.ident, a.iata, a.name, a.type, a.municipality, a.country_code,
           ST_Y(a.location::geometry)::float8 AS lat,
           ST_X(a.location::geometry)::float8 AS lon,
           (CASE WHEN a.iata = upper(@q::text)::bpchar
                   OR a.icao = upper(@q::text)::bpchar
                   OR a.ident = upper(@q::text)
                 THEN 0 ELSE 1
            END)::int4 AS exact_rank,
           (-greatest(similarity(a.name, @q::text),
                      coalesce(similarity(a.municipality, @q::text), 0)))::float8 AS neg_score
    FROM airports a
    WHERE (a.iata = upper(@q::text)::bpchar
           OR a.icao = upper(@q::text)::bpchar
           OR a.ident = upper(@q::text)
           OR a.name % @q::text
           OR a.municipality % @q::text
           OR a.name ILIKE @pattern::text
           OR a.municipality ILIKE @pattern::text)
      AND (sqlc.narg('country')::text IS NULL OR a.country_code = CAST(sqlc.narg('country')::text AS bpchar))
      AND (cardinality(@types::text[]) = 0 OR a.type = ANY (@types::text[]))
      AND (sqlc.narg('has_routes')::bool IS NULL
           OR sqlc.narg('has_routes')::bool = (
                  EXISTS (SELECT 1 FROM routes r WHERE r.src_airport_id = a.id)
               OR EXISTS (SELECT 1 FROM routes r WHERE r.dst_airport_id = a.id)))
)
SELECT k.id, k.ident, k.iata, k.name, k.type, k.municipality, k.country_code,
       k.lat, k.lon, k.exact_rank, k.neg_score
FROM keyed k
WHERE NOT @after::bool
   OR (k.exact_rank, k.neg_score, k.id) > (@after_rank::int4, @after_score::float8, @after_id::int8)
ORDER BY k.exact_rank, k.neg_score, k.id
LIMIT @row_limit::int4;

-- name: CountAirportMatches :one
-- Probe for search: roughly how many airports SearchAirports would score,
-- capped at @cap so a broad term stops counting early. The service picks
-- SearchAirports below the cap and SearchAirportsBroad at it. Both return
-- the same page, so this only has to be a good estimate, and cheap: it
-- counts substring matches only. Those are what make a term broad ("air"
-- is in most names); the similarity check (%) would cost as much as the
-- search itself.
SELECT count(*)::int4
FROM (
    SELECT 1
    FROM airports a
    WHERE (a.name ILIKE @pattern::text
           OR a.municipality ILIKE @pattern::text)
      AND (sqlc.narg('country')::text IS NULL OR a.country_code = CAST(sqlc.narg('country')::text AS bpchar))
      AND (cardinality(@types::text[]) = 0 OR a.type = ANY (@types::text[]))
      AND (sqlc.narg('has_routes')::bool IS NULL
           OR sqlc.narg('has_routes')::bool = (
                  EXISTS (SELECT 1 FROM routes r WHERE r.src_airport_id = a.id)
               OR EXISTS (SELECT 1 FROM routes r WHERE r.dst_airport_id = a.id)))
    LIMIT @cap::int4
) m;

-- name: SearchAirportsBroad :many
-- Same rows, order and cursor as SearchAirports, for terms that match many
-- airports. Instead of scoring every match, it takes three small candidate
-- sets and ranks only those:
--   1. exact code matches (a handful at most);
--   2. the first @row_limit matches in name-similarity order;
--   3. the first @row_limit matches in municipality-similarity order.
-- 2 and 3 walk the GiST indexes from 00004 nearest-first and stop early.
-- Why this is exact: a row's score is the better of its two similarities.
-- If that is its name similarity, every row ahead of it in set 2 has a
-- score at least as good (ties broken by id), so it can't be pushed out of
-- the top @row_limit of set 2 without also being outside the final page.
-- Same for municipality and set 3. pg_trgm ignores case, so ordering by
-- lower(name) gives the same order as name.
WITH cand AS (
    (SELECT a.id
     FROM airports a
     WHERE (a.iata = upper(@q::text)::bpchar
            OR a.icao = upper(@q::text)::bpchar
            OR a.ident = upper(@q::text)))
    UNION
    (SELECT a.id
     FROM airports a
     WHERE (a.name % @q::text
            OR a.municipality % @q::text
            OR a.name ILIKE @pattern::text
            OR a.municipality ILIKE @pattern::text)
       AND (sqlc.narg('country')::text IS NULL OR a.country_code = CAST(sqlc.narg('country')::text AS bpchar))
       AND (cardinality(@types::text[]) = 0 OR a.type = ANY (@types::text[]))
       AND (sqlc.narg('has_routes')::bool IS NULL
            OR sqlc.narg('has_routes')::bool = (
                   EXISTS (SELECT 1 FROM routes r WHERE r.src_airport_id = a.id)
                OR EXISTS (SELECT 1 FROM routes r WHERE r.dst_airport_id = a.id)))
       AND (NOT @after::bool
            OR ((CASE WHEN a.iata = upper(@q::text)::bpchar
                        OR a.icao = upper(@q::text)::bpchar
                        OR a.ident = upper(@q::text)
                      THEN 0 ELSE 1 END)::int4,
                (-greatest(similarity(a.name, @q::text),
                           coalesce(similarity(a.municipality, @q::text), 0)))::float8,
                a.id) > (@after_rank::int4, @after_score::float8, @after_id::int8))
     ORDER BY lower(a.name) <-> lower(@q::text), a.id
     LIMIT @row_limit::int4)
    UNION
    (SELECT a.id
     FROM airports a
     WHERE (a.name % @q::text
            OR a.municipality % @q::text
            OR a.name ILIKE @pattern::text
            OR a.municipality ILIKE @pattern::text)
       AND (sqlc.narg('country')::text IS NULL OR a.country_code = CAST(sqlc.narg('country')::text AS bpchar))
       AND (cardinality(@types::text[]) = 0 OR a.type = ANY (@types::text[]))
       AND (sqlc.narg('has_routes')::bool IS NULL
            OR sqlc.narg('has_routes')::bool = (
                   EXISTS (SELECT 1 FROM routes r WHERE r.src_airport_id = a.id)
                OR EXISTS (SELECT 1 FROM routes r WHERE r.dst_airport_id = a.id)))
       AND (NOT @after::bool
            OR ((CASE WHEN a.iata = upper(@q::text)::bpchar
                        OR a.icao = upper(@q::text)::bpchar
                        OR a.ident = upper(@q::text)
                      THEN 0 ELSE 1 END)::int4,
                (-greatest(similarity(a.name, @q::text),
                           coalesce(similarity(a.municipality, @q::text), 0)))::float8,
                a.id) > (@after_rank::int4, @after_score::float8, @after_id::int8))
     ORDER BY lower(a.municipality) <-> lower(@q::text), a.id
     LIMIT @row_limit::int4)
),
keyed AS (
    SELECT a.id, a.ident, a.iata, a.name, a.type, a.municipality, a.country_code,
           ST_Y(a.location::geometry)::float8 AS lat,
           ST_X(a.location::geometry)::float8 AS lon,
           (CASE WHEN a.iata = upper(@q::text)::bpchar
                   OR a.icao = upper(@q::text)::bpchar
                   OR a.ident = upper(@q::text)
                 THEN 0 ELSE 1
            END)::int4 AS exact_rank,
           (-greatest(similarity(a.name, @q::text),
                      coalesce(similarity(a.municipality, @q::text), 0)))::float8 AS neg_score
    FROM cand
    JOIN airports a USING (id)
    -- Set 1 skipped the filters to stay index-only; apply them here.
    WHERE (sqlc.narg('country')::text IS NULL OR a.country_code = CAST(sqlc.narg('country')::text AS bpchar))
      AND (cardinality(@types::text[]) = 0 OR a.type = ANY (@types::text[]))
      AND (sqlc.narg('has_routes')::bool IS NULL
           OR sqlc.narg('has_routes')::bool = (
                  EXISTS (SELECT 1 FROM routes r WHERE r.src_airport_id = a.id)
               OR EXISTS (SELECT 1 FROM routes r WHERE r.dst_airport_id = a.id)))
)
SELECT k.id, k.ident, k.iata, k.name, k.type, k.municipality, k.country_code,
       k.lat, k.lon, k.exact_rank, k.neg_score
FROM keyed k
WHERE NOT @after::bool
   OR (k.exact_rank, k.neg_score, k.id) > (@after_rank::int4, @after_score::float8, @after_id::int8)
ORDER BY k.exact_rank, k.neg_score, k.id
LIMIT @row_limit::int4;

-- name: ListAirportsNearby :many
-- Airports within radius_m metres of a point, nearest first. ST_DWithin on
-- geography uses the GiST index and measures on the spheroid.
SELECT a.id, a.ident, a.iata, a.name, a.type, a.municipality, a.country_code,
       ST_Y(a.location::geometry)::float8 AS lat,
       ST_X(a.location::geometry)::float8 AS lon,
       (ST_Distance(a.location,
                    ST_SetSRID(ST_MakePoint(@lon::float8, @lat::float8), 4326)::geography)
        / 1000.0)::float8 AS distance_km
FROM airports a
WHERE ST_DWithin(a.location,
                 ST_SetSRID(ST_MakePoint(@lon::float8, @lat::float8), 4326)::geography,
                 @radius_m::float8)
  AND (cardinality(@types::text[]) = 0 OR a.type = ANY (@types::text[]))
ORDER BY distance_km, a.id
LIMIT @row_limit::int4;

-- name: FindAirportByCode :one
-- Resolve a path code (case-insensitive). Lookup order from the spec: a
-- 3-character code matches iata first; otherwise, or with no match, ident;
-- then icao.
SELECT a.id, a.ident, a.iata, a.icao, a.name, a.type, a.municipality,
       a.country_code, a.region_code, a.elevation_ft, a.scheduled_service,
       ST_Y(a.location::geometry)::float8 AS lat,
       ST_X(a.location::geometry)::float8 AS lon,
       c.name AS country_name, c.continent AS country_continent
FROM airports a
JOIN countries c ON c.code = a.country_code
WHERE (length(@code::text) = 3 AND a.iata = upper(@code::text)::bpchar)
   OR a.ident = upper(@code::text)
   OR a.icao = upper(@code::text)::bpchar
ORDER BY CASE
             WHEN length(@code::text) = 3 AND a.iata = upper(@code::text)::bpchar THEN 0
             WHEN a.ident = upper(@code::text) THEN 1
             ELSE 2
         END
LIMIT 1;

-- name: GetAirportStats :one
SELECT (SELECT count(*) FROM routes r WHERE r.src_airport_id = @airport_id::int8)::int8 AS routes_out,
       (SELECT count(*) FROM routes r WHERE r.dst_airport_id = @airport_id::int8)::int8 AS routes_in,
       (SELECT count(DISTINCT r.dst_airport_id) FROM routes r
        WHERE r.src_airport_id = @airport_id::int8)::int8 AS destinations,
       (SELECT count(DISTINCT r.airline_id) FROM routes r
        WHERE r.src_airport_id = @airport_id::int8)::int8 AS airlines;

-- name: ListAirportDestinations :many
-- One row per route touching the airport, with the *other* end (the
-- destination when inbound is false, the origin when true). Rows come
-- sorted so that all rows of one airport pair are adjacent, in the final
-- order: airlines per pair (desc), distance, other ident; then airline
-- name inside a pair. The service groups adjacent rows.
SELECT o.id AS other_id, o.ident, o.iata, o.name, o.type, o.municipality, o.country_code,
       ST_Y(o.location::geometry)::float8 AS lat,
       ST_X(o.location::geometry)::float8 AS lon,
       (max(r.distance_km) OVER w)::float8 AS distance_km,
       (count(*) OVER w)::int8 AS airline_count,
       al.id AS airline_id, al.name AS airline_name, al.iata AS airline_iata,
       r.codeshare, r.stops, r.equipment
FROM routes r
JOIN airports o ON o.id = CASE WHEN @inbound::bool THEN r.src_airport_id ELSE r.dst_airport_id END
JOIN airlines al ON al.id = r.airline_id
WHERE (@inbound::bool AND r.dst_airport_id = @airport_id::int8)
   OR (NOT @inbound::bool AND r.src_airport_id = @airport_id::int8)
WINDOW w AS (PARTITION BY o.id)
ORDER BY airline_count DESC, distance_km, o.ident, o.id, al.name, al.id;
