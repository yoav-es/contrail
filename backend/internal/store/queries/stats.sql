-- Aggregates for the /stats/* endpoints (docs/specs/stats-cache.md).
--
-- Each ranking query takes the measure as @by and orders by it, highest
-- first. Ties are broken by ident or country code with COLLATE "C" (plain
-- byte order), so the order is the same in every database locale and
-- matches Go's string comparison. Rows whose measure is 0 are left out.
-- The cache runs these same queries once with the maximum limit and slices
-- the results, so cached and uncached answers are identical.

-- name: ListTopAirports :many
WITH s AS (
    SELECT r.src_airport_id AS airport_id,
           count(*)::int8                         AS routes,
           count(DISTINCT r.dst_airport_id)::int8 AS destinations,
           count(DISTINCT r.airline_id)::int8     AS airlines
    FROM routes r
    GROUP BY r.src_airport_id
)
SELECT a.ident, a.iata, a.name, a.type, a.municipality, a.country_code,
       ST_Y(a.location::geometry)::float8 AS lat,
       ST_X(a.location::geometry)::float8 AS lon,
       s.routes, s.destinations, s.airlines
FROM s
JOIN airports a ON a.id = s.airport_id
ORDER BY (CASE @by::text
              WHEN 'destinations' THEN s.destinations
              WHEN 'airlines'     THEN s.airlines
              ELSE s.routes
          END) DESC,
         a.ident COLLATE "C"
LIMIT @row_limit::int4;

-- name: ListDistanceBuckets :many
-- Route rows per distance band. Only non-empty bands come back; the
-- service fills the gaps with zeros.
SELECT floor(r.distance_km / @bucket_km::float8)::int8 AS bucket,
       count(*)::int8 AS routes
FROM routes r
GROUP BY 1
ORDER BY 1;

-- name: GetDistanceSummary :one
-- percentile_cont interpolates between rows (continuous percentile).
-- With no routes the aggregates are NULL; coalesce makes them 0 and the
-- service reports null when routes = 0.
SELECT count(*)::int8 AS routes,
       coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY r.distance_km), 0)::float8 AS median_km,
       coalesce(percentile_cont(0.9) WITHIN GROUP (ORDER BY r.distance_km), 0)::float8 AS p90_km,
       coalesce(max(r.distance_km), 0)::float8 AS max_km
FROM routes r;

-- name: ListCountryStats :many
WITH ap AS (
    SELECT a.country_code, count(*)::int8 AS n
    FROM airports a
    GROUP BY a.country_code
),
rt AS (
    SELECT a.country_code, count(*)::int8 AS n
    FROM routes r
    JOIN airports a ON a.id = r.src_airport_id
    GROUP BY a.country_code
),
al AS (
    SELECT l.country_code, count(*)::int8 AS n
    FROM airlines l
    WHERE l.country_code IS NOT NULL
    GROUP BY l.country_code
),
s AS (
    SELECT c.code, c.name, c.continent,
           coalesce(ap.n, 0)::int8 AS airports,
           coalesce(rt.n, 0)::int8 AS routes,
           coalesce(al.n, 0)::int8 AS airlines
    FROM countries c
    LEFT JOIN ap ON ap.country_code = c.code
    LEFT JOIN rt ON rt.country_code = c.code
    LEFT JOIN al ON al.country_code = c.code
),
ranked AS (
    SELECT s.code, s.name, s.continent, s.airports, s.routes, s.airlines,
           (CASE @by::text
                WHEN 'airports' THEN s.airports
                WHEN 'airlines' THEN s.airlines
                ELSE s.routes
            END)::int8 AS measure
    FROM s
)
SELECT k.code, k.name, k.continent, k.airports, k.routes, k.airlines
FROM ranked k
WHERE k.measure > 0
ORDER BY k.measure DESC, k.code COLLATE "C"
LIMIT @row_limit::int4;

-- name: ListNetworkAirports :many
-- Airports with at least one route: rows leaving plus arriving, and the
-- distinct airports they fly to.
WITH o AS (
    SELECT r.src_airport_id AS airport_id, count(*)::int8 AS n,
           count(DISTINCT r.dst_airport_id)::int8 AS destinations
    FROM routes r
    GROUP BY r.src_airport_id
),
i AS (
    SELECT r.dst_airport_id AS airport_id, count(*)::int8 AS n
    FROM routes r
    GROUP BY r.dst_airport_id
),
s AS (
    SELECT coalesce(o.airport_id, i.airport_id) AS airport_id,
           (coalesce(o.n, 0) + coalesce(i.n, 0))::int8 AS routes,
           coalesce(o.destinations, 0)::int8 AS destinations
    FROM o
    FULL JOIN i ON i.airport_id = o.airport_id
)
SELECT a.ident, a.iata, a.name, a.type, a.municipality, a.country_code,
       ST_Y(a.location::geometry)::float8 AS lat,
       ST_X(a.location::geometry)::float8 AS lon,
       s.routes, s.destinations
FROM s
JOIN airports a ON a.id = s.airport_id
ORDER BY s.routes DESC, a.ident COLLATE "C"
LIMIT @row_limit::int4;
