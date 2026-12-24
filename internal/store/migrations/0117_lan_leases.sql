-- Addresses fog leased from the household router's DHCP for a service that
-- joins the home network (apps/lanlease.go). The MAC is the service's for
-- good: kept across releases, so asking again brings the same address back.
CREATE TABLE lan_leases (
    app_id     INTEGER NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    service    TEXT NOT NULL,
    mac        TEXT NOT NULL,
    address    TEXT NOT NULL DEFAULT '', -- '' once given back
    server     TEXT NOT NULL DEFAULT '', -- the DHCP server that gave it
    expires_at TEXT NOT NULL DEFAULT '',
    renewed_at TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (app_id, service)
);
