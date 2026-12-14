-- Admin tokens: the credential a script holds to drive fog without a browser
-- (docs/admin-contract.md). One named token per client, as MCP tokens are,
-- stored as a digest and shown once. They open /admin/v1 and nothing else.
CREATE TABLE admin_tokens (
    id           INTEGER PRIMARY KEY,
    name         TEXT NOT NULL,
    digest       TEXT NOT NULL UNIQUE,
    scope        TEXT NOT NULL,          -- read | write
    created_at   TEXT NOT NULL,
    last_used_at TEXT
);

CREATE UNIQUE INDEX idx_admin_tokens_name ON admin_tokens (name);
