-- Connections (docs/specs/connections.md): itineraries of 1 to 3 legs.
--
-- Two engines answer the same question. The memory engine loads the whole
-- graph once per data version (ListGraphAirports + ListGraphLegs); the sql
-- engine runs SearchConnections on every request. Both must return
-- identical results, so they share these rules:
--   * a path's total is (k1 + k2) + k3, summed left to right in float8,
--     and kept when total <= @cap (max_detour x direct, computed in Go);
--   * ties are broken by legs, then the idents of the connecting airports
--     in byte order (COLLATE "C", as Go compares strings);
--   * airlines within a leg are ordered by name, then id, in the database
--     collation (the memory engine keeps the order of ListGraphLegs).

-- name: GetAirportDistanceKm :one
-- Great-circle (spheroid) distance between two airports, in km.
SELECT (ST_Distance(a.location, b.location) / 1000.0)::float8 AS km
FROM airports a, airports b
WHERE a.id = @from_id::int8 AND b.id = @to_id::int8;

-- name: ListGraphAirports :many
-- Every airport with at least one route, for the in-memory graph.
SELECT a.id, a.ident, a.iata, a.name, a.type, a.municipality, a.country_code,
       ST_Y(a.location::geometry)::float8 AS lat,
       ST_X(a.location::geometry)::float8 AS lon
FROM airports a
WHERE EXISTS (SELECT 1 FROM routes r WHERE r.src_airport_id = a.id)
   OR EXISTS (SELECT 1 FROM routes r WHERE r.dst_airport_id = a.id)
ORDER BY a.id;

-- name: ListGraphLegs :many
-- Every route row with its airline, grouped by airport pair.
SELECT r.src_airport_id, r.dst_airport_id, r.distance_km,
       al.id AS airline_id, al.name AS airline_name, al.iata AS airline_iata,
       r.codeshare, r.stops
FROM routes r
JOIN airlines al ON al.id = r.airline_id
ORDER BY r.src_airport_id, r.dst_airport_id, al.name, al.id;

-- name: SearchConnections :many
-- One row per (itinerary, leg, airline), for the best @row_limit
-- itineraries. @max_legs is max_stops + 1.
--   outl: legs leaving the origin; inl: legs arriving at the destination;
--   mid: middle legs from an outl end to an inl start (3-leg paths only).
-- Simple paths: routes never have src = dst, so only "the first stop is
-- not the destination" and "the second stop is not the origin" remain.
WITH outl AS (
    SELECT DISTINCT r.dst_airport_id AS b, r.distance_km AS km
    FROM routes r
    WHERE r.src_airport_id = @from_id::int8
      AND r.distance_km <= @cap::float8
),
inl AS (
    SELECT DISTINCT r.src_airport_id AS c, r.distance_km AS km
    FROM routes r
    WHERE r.dst_airport_id = @to_id::int8
      AND r.distance_km <= @cap::float8
),
mid AS (
    SELECT DISTINCT r.src_airport_id AS b, r.dst_airport_id AS c, r.distance_km AS km
    FROM routes r
    WHERE @max_legs::int4 >= 3
      AND r.src_airport_id IN (SELECT o.b FROM outl o)
      AND r.dst_airport_id IN (SELECT i.c FROM inl i)
),
paths AS (
    SELECT NULL::int8 AS b, NULL::int8 AS c,
           o.km AS k1, NULL::float8 AS k2, NULL::float8 AS k3,
           o.km AS total, 1::int4 AS legs
    FROM outl o
    WHERE o.b = @to_id::int8
    UNION ALL
    SELECT o.b, NULL::int8, o.km, i.km, NULL::float8, o.km + i.km, 2::int4
    FROM outl o
    JOIN inl i ON i.c = o.b
    WHERE @max_legs::int4 >= 2
      AND o.b <> @to_id::int8
      AND o.km + i.km <= @cap::float8
    UNION ALL
    SELECT o.b, m.c, o.km, m.km, i.km, o.km + m.km + i.km, 3::int4
    FROM outl o
    JOIN mid m ON m.b = o.b
    JOIN inl i ON i.c = m.c
    WHERE o.b <> @to_id::int8
      AND m.c <> @from_id::int8
      AND o.km + m.km <= @cap::float8
      AND o.km + m.km + i.km <= @cap::float8
),
with_common AS (
    -- With same_airline, the airlines that have a route on every leg.
    SELECT p.b, p.c, p.k1, p.k2, p.k3, p.total, p.legs,
           (CASE WHEN @same_airline::bool THEN ARRAY(
                SELECT r1.airline_id
                FROM routes r1
                WHERE r1.src_airport_id = @from_id::int8
                  AND r1.dst_airport_id = coalesce(p.b, @to_id::int8)
                  AND (p.b IS NULL OR EXISTS (
                          SELECT 1 FROM routes r2
                          WHERE r2.airline_id = r1.airline_id
                            AND r2.src_airport_id = p.b
                            AND r2.dst_airport_id = coalesce(p.c, @to_id::int8)))
                  AND (p.c IS NULL OR EXISTS (
                          SELECT 1 FROM routes r3
                          WHERE r3.airline_id = r1.airline_id
                            AND r3.src_airport_id = p.c
                            AND r3.dst_airport_id = @to_id::int8)))
            END)::int8[] AS common
    FROM paths p
),
top AS (
    SELECT w.b, w.c, w.k1, w.k2, w.k3, w.total, w.legs, w.common,
           row_number() OVER (ORDER BY w.total, w.legs,
                                       ab.ident COLLATE "C", ac.ident COLLATE "C")::int8 AS rank
    FROM with_common w
    LEFT JOIN airports ab ON ab.id = w.b
    LEFT JOIN airports ac ON ac.id = w.c
    WHERE NOT @same_airline::bool OR cardinality(w.common) > 0
    ORDER BY rank
    LIMIT @row_limit::int4
),
legs AS (
    SELECT t.rank, t.total, t.common, 1::int4 AS leg_no,
           @from_id::int8 AS src, coalesce(t.b, @to_id::int8) AS dst, t.k1 AS km
    FROM top t
    UNION ALL
    SELECT t.rank, t.total, t.common, 2::int4, t.b, coalesce(t.c, @to_id::int8), t.k2
    FROM top t
    WHERE t.b IS NOT NULL
    UNION ALL
    SELECT t.rank, t.total, t.common, 3::int4, t.c, @to_id::int8, t.k3
    FROM top t
    WHERE t.c IS NOT NULL
)
SELECT l.rank::int8 AS rank, l.leg_no::int4 AS leg_no,
       l.total::float8 AS total_km, l.km::float8 AS leg_km,
       s.ident AS src_ident, s.iata AS src_iata, s.name AS src_name, s.type AS src_type,
       s.municipality AS src_municipality, s.country_code AS src_country_code,
       ST_Y(s.location::geometry)::float8 AS src_lat,
       ST_X(s.location::geometry)::float8 AS src_lon,
       d.ident AS dst_ident, d.iata AS dst_iata, d.name AS dst_name, d.type AS dst_type,
       d.municipality AS dst_municipality, d.country_code AS dst_country_code,
       ST_Y(d.location::geometry)::float8 AS dst_lat,
       ST_X(d.location::geometry)::float8 AS dst_lon,
       al.id AS airline_id, al.name AS airline_name, al.iata AS airline_iata,
       r.codeshare, r.stops
FROM legs l
JOIN routes r ON r.src_airport_id = l.src AND r.dst_airport_id = l.dst
JOIN airlines al ON al.id = r.airline_id
JOIN airports s ON s.id = l.src
JOIN airports d ON d.id = l.dst
WHERE NOT @same_airline::bool OR r.airline_id = ANY (l.common)
ORDER BY l.rank, l.leg_no, al.name, al.id;
