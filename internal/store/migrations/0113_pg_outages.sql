-- Stretches the shared Postgres (fog-postgres) could not be reached, as
-- fog's watcher saw them (internal/pgwatch). planned marks one fog brought
-- about itself — recreating the container for a new setting, a major
-- upgrade — and reason says which. An outage is the one thing the household
-- is told about; the connection errors every app reports during it are
-- counted here, per app, instead of each opening an error group.
CREATE TABLE pg_outages (
    id          INTEGER PRIMARY KEY,
    started_at  TEXT NOT NULL,
    ended_at    TEXT,
    planned     INTEGER NOT NULL DEFAULT 0,
    reason      TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX idx_pg_outages_open ON pg_outages((1)) WHERE ended_at IS NULL;
CREATE INDEX idx_pg_outages_started ON pg_outages(started_at);

CREATE TABLE pg_outage_errors (
    outage_id  INTEGER NOT NULL REFERENCES pg_outages(id) ON DELETE CASCADE,
    app_name   TEXT NOT NULL,
    events     INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (outage_id, app_name)
);
