-- What an app was made from: the catalog entry or imported manifest, as it
-- stood on the day. Revisions are pruned and every save replaces the spec,
-- so without this nothing says what an app started as, what was changed
-- here since, or what its source has changed since.
CREATE TABLE app_origins (
    app_id     INTEGER PRIMARY KEY REFERENCES apps(id) ON DELETE CASCADE,
    kind       TEXT NOT NULL,              -- catalog | manifest
    catalog    TEXT NOT NULL DEFAULT '',   -- the catalog's name, for kind catalog
    entry      TEXT NOT NULL DEFAULT '',   -- the entry's id in it
    manifest   TEXT NOT NULL,              -- AppSpec JSON as the source gave it
    created_at TEXT NOT NULL
);
