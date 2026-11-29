-- The instance IDs this fog has renewed away from (federation.identity.renew).
-- A person's address, and so the `sub` every sign-in app holds for them,
-- carries the instance ID; an ID token names each address the person had
-- under a retired ID (fog_previous_sub), so an app that linked them before
-- a renewal finds them again instead of meeting a stranger.
CREATE TABLE fed_identity_retired (
    instance_id TEXT PRIMARY KEY,
    retired_at  TEXT NOT NULL
);

-- A fog renewed before this table existed recorded the old ID only in the
-- ledger; carry it from there.
INSERT OR IGNORE INTO fed_identity_retired (instance_id, retired_at)
SELECT json_extract(detail, '$.from'), at
  FROM audit_log
 WHERE action = 'federation.identity.renew'
   AND json_valid(detail)
   AND COALESCE(json_extract(detail, '$.from'), '') <> '';
