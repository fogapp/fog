-- A case's plan (docs/maintenance.md): the frozen description of what
-- applying its patch does, approved as a whole. Once applied, the commit it
-- deployed and how long fog watches it before calling the case done.
ALTER TABLE maintenance_cases ADD COLUMN plan TEXT NOT NULL DEFAULT '';
ALTER TABLE maintenance_cases ADD COLUMN applied_commit TEXT NOT NULL DEFAULT '';
ALTER TABLE maintenance_cases ADD COLUMN applied_at TEXT NOT NULL DEFAULT '';
ALTER TABLE maintenance_cases ADD COLUMN watch_until TEXT NOT NULL DEFAULT '';
