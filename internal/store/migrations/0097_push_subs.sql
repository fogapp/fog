-- Web Push belongs to fog, not to chat: a person's subscriptions are theirs,
-- made by a signed-in browser, and any part of fog — or an app, through
-- /app/v1/notify — may reach them (docs/notify-contract.md). A subscription
-- goes with the session that made it, so signing a browser out stops its
-- pushes; the ones chat devices made carry over with no session and live
-- until the push service says they are gone.

CREATE TABLE push_subs (
    id          INTEGER PRIMARY KEY,
    person_id   INTEGER NOT NULL REFERENCES people(id) ON DELETE CASCADE,
    session_id  INTEGER REFERENCES people_sessions(id) ON DELETE CASCADE,
    endpoint    TEXT NOT NULL UNIQUE,
    p256dh      TEXT NOT NULL,
    auth        TEXT NOT NULL,
    created_at  TEXT NOT NULL,
    failures    INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_push_subs_person ON push_subs(person_id);

INSERT INTO push_subs (person_id, endpoint, p256dh, auth, created_at, failures)
SELECT d.person_id, ps.endpoint, ps.p256dh, ps.auth, ps.created_at, ps.failures
FROM chat_push_subs ps JOIN people_devices d ON d.id = ps.device_id
WHERE d.revoked_at IS NULL;

DROP TABLE chat_push_subs;
