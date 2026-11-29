-- Maintenance cases (docs/maintenance.md): one investigation each, opened
-- from an Inbox item or asked for, holding the conversation with the
-- mechanic. Messages are the model's own turns, kept as the API takes them
-- so a case resumes across restarts exactly where it stopped.
CREATE TABLE maintenance_cases (
	id          INTEGER PRIMARY KEY,
	app         TEXT NOT NULL DEFAULT '',
	kind        TEXT NOT NULL CHECK (kind IN ('fix', 'change', 'port')),
	title       TEXT NOT NULL,
	source      TEXT NOT NULL DEFAULT '',
	status      TEXT NOT NULL,
	created_by  TEXT NOT NULL,
	created_at  TEXT NOT NULL,
	updated_at  TEXT NOT NULL,
	closed_at   TEXT NOT NULL DEFAULT '',
	-- The patch the mechanic proposed (a commit in the case's workspace) and
	-- the commit it was made on.
	proposal    TEXT NOT NULL DEFAULT '',
	proposal_base TEXT NOT NULL DEFAULT '',
	-- Tokens spent so far, input and output together: the case's budget.
	tokens      INTEGER NOT NULL DEFAULT 0,
	error       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX maintenance_cases_source ON maintenance_cases (source);

CREATE TABLE maintenance_case_messages (
	id         INTEGER PRIMARY KEY,
	case_id    INTEGER NOT NULL REFERENCES maintenance_cases (id) ON DELETE CASCADE,
	role       TEXT NOT NULL CHECK (role IN ('user', 'assistant')),
	-- author is who wrote a user turn: a person's handle, or "fog" for tool
	-- results the mechanic's own tools produced.
	author     TEXT NOT NULL DEFAULT '',
	content    TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE INDEX maintenance_case_messages_case ON maintenance_case_messages (case_id, id);
