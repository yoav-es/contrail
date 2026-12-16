-- Live layer (M5): poll health log, current aircraft state, position history.
-- Behaviour: docs/specs/live-ingestion.md.

-- +goose Up

-- One row per poll attempt, successful or not. Feeds /live/status and the
-- "live ingestion" dashboard.
CREATE TABLE poll_runs (
    id                bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source            text        NOT NULL,        -- replay | opensky | adsblol
    started_at        timestamptz NOT NULL,
    finished_at       timestamptz NOT NULL,
    status            text        NOT NULL CHECK (status IN ('ok', 'rate_limited', 'error')),
    aircraft_count    integer     NOT NULL DEFAULT 0 CHECK (aircraft_count >= 0),
    credits_remaining integer,                     -- null when the source has no credits (replay)
    error             text                         -- short message when status <> 'ok'
);

CREATE INDEX poll_runs_started_idx ON poll_runs (started_at DESC);

-- Current state: the latest report of every aircraft, one row each,
-- overwritten on every poll. /live/aircraft reads this small table instead
-- of searching the history.
CREATE TABLE aircraft (
    source           text        NOT NULL,
    icao24           text        NOT NULL CHECK (icao24 ~ '^[0-9a-f]{6}$'), -- transponder address, lowercase hex
    callsign         text,
    origin_country   text,
    first_seen       timestamptz NOT NULL,
    last_seen        timestamptz NOT NULL,
    location         geography(Point, 4326) NOT NULL,
    baro_altitude_m  real,
    velocity_ms      real,
    heading_deg      real CHECK (heading_deg >= 0 AND heading_deg < 360),
    vertical_rate_ms real,
    on_ground        boolean     NOT NULL,
    PRIMARY KEY (source, icao24)
);

CREATE INDEX aircraft_location_idx ON aircraft USING gist (location);
CREATE INDEX aircraft_last_seen_idx ON aircraft (last_seen DESC);

-- History: every report, partitioned by UTC day. The poller creates the
-- daily partitions ahead of time and drops old ones (retention), which is
-- instant, unlike DELETE. The partition key must be part of the primary key.
CREATE TABLE positions (
    source           text        NOT NULL,
    icao24           text        NOT NULL,
    observed_at      timestamptz NOT NULL,
    poll_run_id      bigint      NOT NULL,         -- no FK: high-volume table, rows age out by partition
    location         geography(Point, 4326) NOT NULL,
    baro_altitude_m  real,
    velocity_ms      real,
    heading_deg      real,
    vertical_rate_ms real,
    on_ground        boolean     NOT NULL,
    callsign         text,
    PRIMARY KEY (source, icao24, observed_at)
) PARTITION BY RANGE (observed_at);

-- Indexes on a partitioned table are created on every partition, including
-- the ones the poller creates later.
CREATE INDEX positions_observed_idx ON positions (observed_at);

-- +goose Down
DROP TABLE positions;
DROP TABLE aircraft;
DROP TABLE poll_runs;
