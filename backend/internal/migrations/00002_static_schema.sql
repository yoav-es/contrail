-- +goose Up
-- Static reference data: countries, airports, airlines, aircraft types, routes,
-- plus import bookkeeping. Loaded by cmd/importer; read by the API.
--
-- Sources:
--   countries, airports       OurAirports (public domain)
--   airlines, routes, planes  OpenFlights (ODbL; attribution + share-alike)

CREATE TABLE countries (
    code      char(2) PRIMARY KEY,          -- ISO 3166-1 alpha-2
    name      text    NOT NULL,
    continent char(2) NOT NULL CHECK (continent IN ('AF','AN','AS','EU','NA','OC','SA'))
);

CREATE TABLE airports (
    id                bigint  PRIMARY KEY,  -- OurAirports id (stable across imports)
    ident             text    NOT NULL UNIQUE, -- OurAirports ident, e.g. "LLBG"
    iata              char(3),              -- e.g. "TLV"; NULL for most small fields
    icao              char(4),
    name              text    NOT NULL,
    type              text    NOT NULL CHECK (type IN
                          ('large_airport','medium_airport','small_airport','seaplane_base')),
    municipality      text,
    country_code      char(2) NOT NULL REFERENCES countries (code),
    region_code       text,                 -- ISO 3166-2, e.g. "IL-M"
    elevation_ft      integer,
    scheduled_service boolean NOT NULL,
    location          geography(Point, 4326) NOT NULL
);

-- IATA codes must be unique when present. OurAirports has a few duplicates;
-- the importer keeps one (see docs) and logs the rest to import_issues.
CREATE UNIQUE INDEX airports_iata_key ON airports (iata) WHERE iata IS NOT NULL;
CREATE INDEX airports_icao_idx         ON airports (icao) WHERE icao IS NOT NULL;
CREATE INDEX airports_country_idx      ON airports (country_code);
CREATE INDEX airports_location_gix     ON airports USING gist (location);
CREATE INDEX airports_name_trgm        ON airports USING gin (name gin_trgm_ops);
CREATE INDEX airports_municipality_trgm ON airports USING gin (municipality gin_trgm_ops);

CREATE TABLE airlines (
    id           bigint  PRIMARY KEY,       -- OpenFlights airline id
    name         text    NOT NULL,
    alias        text,
    iata         char(2),                   -- NOT unique: IATA codes get reused
    icao         char(3),
    callsign     text,
    country_code char(2) REFERENCES countries (code), -- NULL when the name can't be mapped
    active       boolean NOT NULL
);

CREATE INDEX airlines_iata_idx    ON airlines (iata) WHERE iata IS NOT NULL;
CREATE INDEX airlines_icao_idx    ON airlines (icao) WHERE icao IS NOT NULL;
CREATE INDEX airlines_country_idx ON airlines (country_code);
CREATE INDEX airlines_name_trgm   ON airlines USING gin (name gin_trgm_ops);

CREATE TABLE aircraft_types (
    id   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL,
    iata char(3) UNIQUE,                    -- what routes.equipment refers to
    icao char(4)
);

CREATE TABLE routes (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    airline_id     bigint   NOT NULL REFERENCES airlines (id),
    src_airport_id bigint   NOT NULL REFERENCES airports (id),
    dst_airport_id bigint   NOT NULL REFERENCES airports (id),
    codeshare      boolean  NOT NULL,
    stops          smallint NOT NULL CHECK (stops >= 0),
    equipment      text[]   NOT NULL DEFAULT '{}', -- aircraft_types.iata codes
    distance_km    double precision NOT NULL CHECK (distance_km >= 0), -- great-circle, set by importer via PostGIS
    UNIQUE (airline_id, src_airport_id, dst_airport_id),
    CHECK (src_airport_id <> dst_airport_id)
);

CREATE INDEX routes_src_idx ON routes (src_airport_id);
CREATE INDEX routes_dst_idx ON routes (dst_airport_id);

-- Import bookkeeping: one row per source file per run.
CREATE TABLE import_runs (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source        text        NOT NULL,     -- e.g. "ourairports/airports.csv"
    checksum      text        NOT NULL,     -- sha256 of the downloaded file
    started_at    timestamptz NOT NULL DEFAULT now(),
    finished_at   timestamptz,
    status        text        NOT NULL DEFAULT 'running'
                      CHECK (status IN ('running','succeeded','failed','skipped')),
    rows_loaded   integer     NOT NULL DEFAULT 0,
    rows_rejected integer     NOT NULL DEFAULT 0
);

CREATE INDEX import_runs_source_idx ON import_runs (source, started_at DESC);

-- Rows the importer could not load, kept for the data-quality report.
CREATE TABLE import_issues (
    id      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    run_id  bigint NOT NULL REFERENCES import_runs (id) ON DELETE CASCADE,
    kind    text   NOT NULL,                -- e.g. "unmatched_airport", "duplicate_iata"
    detail  text   NOT NULL,
    raw_row text
);

CREATE INDEX import_issues_run_idx ON import_issues (run_id, kind);

-- +goose Down
DROP TABLE import_issues;
DROP TABLE import_runs;
DROP TABLE routes;
DROP TABLE aircraft_types;
DROP TABLE airlines;
DROP TABLE airports;
DROP TABLE countries;
