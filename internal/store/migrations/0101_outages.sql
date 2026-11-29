-- Each stretch the Internet was unreachable from this machine, as fog's
-- connectivity monitor saw it (internal/connectivity). One row is open —
-- ended_at NULL — while an outage lasts, so a fogd restarted in the middle
-- of one knows it is still in it. The rest are history: what the "Internet
-- was down from 14:02 to 16:40" notice is written from.

CREATE TABLE outages (
    id          INTEGER PRIMARY KEY,
    started_at  TEXT NOT NULL,
    ended_at    TEXT
);
CREATE UNIQUE INDEX idx_outages_open ON outages((1)) WHERE ended_at IS NULL;
