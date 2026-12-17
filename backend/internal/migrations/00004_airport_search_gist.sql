-- Ordered ("nearest first") trigram indexes for broad airport searches.
-- Behaviour: docs/specs/api-static.md, "Search performance".
--
-- The GIN trigram indexes from 00002 find matching rows fast but can't
-- return them in similarity order. For a word like "air", which appears in
-- most airport names, Postgres had to score and sort ~43k rows. A GiST
-- trigram index can be scanned in `<->` (distance) order, so the query
-- stops after one page.
--
-- They index lower(name), not name: trigram similarity ignores case, so the
-- order is the same, but the planner can't pick these for the plain
-- `name % q` filters, which stay on the faster GIN indexes.

-- +goose Up
CREATE INDEX airports_name_trgm_gist         ON airports USING gist (lower(name) gist_trgm_ops);
CREATE INDEX airports_municipality_trgm_gist ON airports USING gist (lower(municipality) gist_trgm_ops);

-- +goose Down
DROP INDEX airports_municipality_trgm_gist;
DROP INDEX airports_name_trgm_gist;
