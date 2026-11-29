-- Problems fog handed to Devop instead of working itself
-- (docs/maintenance.md › Handing over to Devop). One row per source
-- ("error:12"): the key Devop knows it by, whether it still stands, and
-- what Devop last said about it, kept so the Inbox reads without a call.
CREATE TABLE handoffs (
	id           INTEGER PRIMARY KEY,
	source       TEXT NOT NULL UNIQUE,
	app          TEXT NOT NULL,
	key          TEXT NOT NULL,
	status       TEXT NOT NULL CHECK (status IN ('standing', 'withdrawn')),
	-- Devop's last answer, as it gave it (JSON), and when fog last asked.
	answer       TEXT NOT NULL DEFAULT '',
	checked_at   TEXT NOT NULL DEFAULT '',
	-- Why the last call to Devop failed, "" when it didn't.
	error        TEXT NOT NULL DEFAULT '',
	-- The commit the app ran while Devop had merged nothing, and — once a
	-- deploy follows Devop's merge — the commit being watched and since when.
	base_commit  TEXT NOT NULL DEFAULT '',
	watch_commit TEXT NOT NULL DEFAULT '',
	watch_since  TEXT NOT NULL DEFAULT '',
	created_by   TEXT NOT NULL,
	created_at   TEXT NOT NULL,
	updated_at   TEXT NOT NULL,
	withdrawn_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX handoffs_status ON handoffs (status);
