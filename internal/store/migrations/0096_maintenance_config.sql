-- A case's config proposal (docs/maintenance.md, "Configuration changes"):
-- spec changes the mechanic proposes instead of a patch, as JSON
-- (maintenance.ConfigProposal). Once applied, its probation: the revisions it
-- wrote and the baseline it is held to, which is what a revert reads.
ALTER TABLE maintenance_cases ADD COLUMN config_proposal TEXT NOT NULL DEFAULT '';
ALTER TABLE maintenance_cases ADD COLUMN probation TEXT NOT NULL DEFAULT '';
