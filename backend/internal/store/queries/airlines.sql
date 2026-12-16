-- Airline search, detail and network. Pagination works as described at the
-- top of airports.sql.

-- name: ListAirlines :many
-- Browse (no q): number of routes (desc), then name, then id.
WITH keyed AS (
    SELECT al.id, al.name, al.iata, al.icao, al.country_code, al.active,
           (-(SELECT count(*) FROM routes r WHERE r.airline_id = al.id))::int8 AS neg_routes
    FROM airlines al
    WHERE (sqlc.narg('country')::text IS NULL OR al.country_code = CAST(sqlc.narg('country')::text AS bpchar))
      AND (sqlc.narg('active')::bool IS NULL OR al.active = sqlc.narg('active')::bool)
)
SELECT k.id, k.name, k.iata, k.icao, k.country_code, k.active, k.neg_routes
FROM keyed k
WHERE NOT @after::bool
   OR (k.neg_routes, k.name, k.id) > (@after_neg_routes::int8, @after_name::text, @after_id::int8)
ORDER BY k.neg_routes, k.name, k.id
LIMIT @row_limit::int4;

-- name: SearchAirlines :many
-- Search (q): exact IATA/ICAO matches first, then fuzzy name matches
-- (trigram % operator or ILIKE substring), best similarity first, then id.
WITH keyed AS (
    SELECT al.id, al.name, al.iata, al.icao, al.country_code, al.active,
           (CASE WHEN al.iata = upper(@q::text)::bpchar
                   OR al.icao = upper(@q::text)::bpchar
                 THEN 0 ELSE 1
            END)::int4 AS exact_rank,
           (-similarity(al.name, @q::text))::float8 AS neg_score
    FROM airlines al
    WHERE (al.iata = upper(@q::text)::bpchar
           OR al.icao = upper(@q::text)::bpchar
           OR al.name % @q::text
           OR al.name ILIKE @pattern::text)
      AND (sqlc.narg('country')::text IS NULL OR al.country_code = CAST(sqlc.narg('country')::text AS bpchar))
      AND (sqlc.narg('active')::bool IS NULL OR al.active = sqlc.narg('active')::bool)
)
SELECT k.id, k.name, k.iata, k.icao, k.country_code, k.active, k.exact_rank, k.neg_score
FROM keyed k
WHERE NOT @after::bool
   OR (k.exact_rank, k.neg_score, k.id) > (@after_rank::int4, @after_score::float8, @after_id::int8)
ORDER BY k.exact_rank, k.neg_score, k.id
LIMIT @row_limit::int4;

-- name: GetAirline :one
SELECT al.id, al.name, al.alias, al.iata, al.icao, al.callsign, al.country_code, al.active,
       c.name AS country_name, c.continent AS country_continent
FROM airlines al
LEFT JOIN countries c ON c.code = al.country_code
WHERE al.id = @id::int8;

-- name: GetAirlineStats :one
-- Airports served as origin or destination, and their distinct countries.
WITH served AS (
    SELECT r.src_airport_id AS airport_id FROM routes r WHERE r.airline_id = @airline_id::int8
    UNION
    SELECT r.dst_airport_id FROM routes r WHERE r.airline_id = @airline_id::int8
)
SELECT (SELECT count(*) FROM routes r WHERE r.airline_id = @airline_id::int8)::int8 AS routes,
       (SELECT count(*) FROM served)::int8 AS airports,
       (SELECT count(DISTINCT a.country_code)
        FROM served s JOIN airports a ON a.id = s.airport_id)::int8 AS countries;

-- name: ListAirlineRoutes :many
-- The airline's network, ordered by origin IATA (else ident), then
-- destination, then id.
SELECT r.id, r.distance_km, r.codeshare, r.stops, r.equipment,
       s.ident AS src_ident, s.iata AS src_iata, s.name AS src_name, s.type AS src_type,
       s.municipality AS src_municipality, s.country_code AS src_country_code,
       ST_Y(s.location::geometry)::float8 AS src_lat,
       ST_X(s.location::geometry)::float8 AS src_lon,
       d.ident AS dst_ident, d.iata AS dst_iata, d.name AS dst_name, d.type AS dst_type,
       d.municipality AS dst_municipality, d.country_code AS dst_country_code,
       ST_Y(d.location::geometry)::float8 AS dst_lat,
       ST_X(d.location::geometry)::float8 AS dst_lon
FROM routes r
JOIN airports s ON s.id = r.src_airport_id
JOIN airports d ON d.id = r.dst_airport_id
WHERE r.airline_id = @airline_id::int8
ORDER BY coalesce(s.iata::text, s.ident), coalesce(d.iata::text, d.ident), r.id;
