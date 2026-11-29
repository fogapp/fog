-- Alerts fog could not push because the Internet was down
-- (internal/notify). Each waits here and goes out, oldest first, when it is
-- back. Only alerts are kept: good news from during an outage is not worth
-- a late push.

CREATE TABLE alert_outbox (
    id          INTEGER PRIMARY KEY,
    created_at  TEXT NOT NULL,
    title       TEXT NOT NULL,
    body        TEXT NOT NULL
);
