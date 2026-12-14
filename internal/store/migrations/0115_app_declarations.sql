-- The manifest last applied to an app from outside (/admin/v1), kept so the
-- next apply can tell what the declaration stopped naming from what fog or
-- its operator added here. Unlike an origin, which is a fact about how the
-- app was made, this is replaced by every apply.
CREATE TABLE app_declarations (
    app_id     INTEGER PRIMARY KEY REFERENCES apps(id) ON DELETE CASCADE,
    manifest   TEXT NOT NULL,   -- AppSpec JSON as it was applied
    actor      TEXT NOT NULL,   -- who applied it, as the audit log names them
    applied_at TEXT NOT NULL
);
