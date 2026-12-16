-- Queries the API reads. One file per area (airports.sql, airlines.sql, ...).
-- Write plain SQL; sqlc generates a typed Go method for each named query.

-- name: CountAirports :one
SELECT count(*) FROM airports;
