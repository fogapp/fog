-- When someone last opened an error, issue or notice in the Inbox. The
-- bell counts only what nobody has opened yet; anything that comes back
-- (an error regresses, an issue recurs or changes past its ack, a notice
-- is posted again) clears it, so it counts again.
ALTER TABLE error_groups ADD COLUMN viewed_at TEXT;
ALTER TABLE issues ADD COLUMN viewed_at TEXT;
ALTER TABLE notices ADD COLUMN viewed_at TEXT;
