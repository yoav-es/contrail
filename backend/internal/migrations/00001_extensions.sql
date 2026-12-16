-- +goose Up
-- PostGIS: geography types, spatial indexes, distance functions.
CREATE EXTENSION IF NOT EXISTS postgis;
-- pg_trgm: trigram indexes for fuzzy, typo-tolerant text search.
CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- +goose Down
DROP EXTENSION IF EXISTS pg_trgm;
DROP EXTENSION IF EXISTS postgis;
