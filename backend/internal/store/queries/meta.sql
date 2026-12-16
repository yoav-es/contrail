-- Queries the API reads. One file per area (airports.sql, airlines.sql, ...).
-- Write plain SQL; sqlc generates a typed Go method for each named query.

-- name: CountAirports :one
SELECT count(*) FROM airports;

-- name: GetDataVersion :one
-- The data version: the newest succeeded import run, 0 before any import.
-- It is part of every ETag and tells the cache when to rebuild.
SELECT coalesce(max(id), 0)::int8 AS version
FROM import_runs
WHERE status = 'succeeded';
