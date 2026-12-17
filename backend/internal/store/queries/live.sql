-- The live layer (docs/specs/live-ingestion.md). The poller's write path
-- (COPY, staging table, partition DDL) is plain pgx in internal/poller:
-- sqlc can't type a temporary table created at run time.

-- name: ListSimRoutes :many
-- Every non-codeshare route with what the simulator needs. The simulator
-- sorts them itself, so the fleet only depends on the rows, not the order.
SELECT r.src_airport_id,
       r.dst_airport_id,
       ST_Y(s.location::geometry)::float8 AS src_lat,
       ST_X(s.location::geometry)::float8 AS src_lon,
       ST_Y(d.location::geometry)::float8 AS dst_lat,
       ST_X(d.location::geometry)::float8 AS dst_lon,
       coalesce(al.icao::text, '')::text  AS airline_icao,
       coalesce(c.name, '')::text         AS airline_country
FROM routes r
JOIN airports s  ON s.id = r.src_airport_id
JOIN airports d  ON d.id = r.dst_airport_id
JOIN airlines al ON al.id = r.airline_id
LEFT JOIN countries c ON c.code = al.country_code
WHERE NOT r.codeshare
ORDER BY r.src_airport_id, r.dst_airport_id, r.airline_id;

-- name: GetLatestPollRun :one
SELECT source, finished_at
FROM poll_runs
ORDER BY started_at DESC, id DESC
LIMIT 1;

-- name: GetLatestSuccessfulPollRun :one
SELECT finished_at, aircraft_count
FROM poll_runs
WHERE status = 'ok'
ORDER BY started_at DESC, id DESC
LIMIT 1;

-- name: CountPollRunsSince :one
SELECT count(*)::int8                               AS polls,
       count(*) FILTER (WHERE status <> 'ok')::int8 AS failures
FROM poll_runs
WHERE started_at > @since::timestamptz;

-- name: CountSourcePollRunsSince :one
-- Polls of one source since @since, whatever their status: the adsblol
-- source counts each as one request against its daily budget.
SELECT count(*)::int8
FROM poll_runs
WHERE source = @source::text
  AND started_at >= @since::timestamptz;

-- name: ListLiveAircraftInBox :many
-- Aircraft seen since @since inside the box, using the GiST index.
-- A geography box has great-circle edges, not lines of latitude, so the
-- index condition uses a slightly larger box (@idx_*, densified to 1°
-- segments so its edges follow the parallels) and the exact, inclusive
-- test is done on the coordinates.
SELECT source, icao24, callsign, origin_country, last_seen,
       ST_Y(location::geometry)::float8 AS lat,
       ST_X(location::geometry)::float8 AS lon,
       baro_altitude_m, velocity_ms, heading_deg, vertical_rate_ms, on_ground
FROM aircraft
WHERE last_seen >= @since::timestamptz
  AND location && ST_Segmentize(ST_MakeEnvelope(@idx_min_lon::float8, @idx_min_lat::float8,
                                                @idx_max_lon::float8, @idx_max_lat::float8, 4326), 1)::geography
  AND ST_X(location::geometry) BETWEEN @min_lon::float8 AND @max_lon::float8
  AND ST_Y(location::geometry) BETWEEN @min_lat::float8 AND @max_lat::float8
ORDER BY icao24, source
LIMIT @row_limit::int4;

-- name: ListLiveAircraftExact :many
-- The same without the index condition: for the whole world and for boxes
-- too large or too close to a pole for a geography box.
SELECT source, icao24, callsign, origin_country, last_seen,
       ST_Y(location::geometry)::float8 AS lat,
       ST_X(location::geometry)::float8 AS lon,
       baro_altitude_m, velocity_ms, heading_deg, vertical_rate_ms, on_ground
FROM aircraft
WHERE last_seen >= @since::timestamptz
  AND ST_X(location::geometry) BETWEEN @min_lon::float8 AND @max_lon::float8
  AND ST_Y(location::geometry) BETWEEN @min_lat::float8 AND @max_lat::float8
ORDER BY icao24, source
LIMIT @row_limit::int4;
