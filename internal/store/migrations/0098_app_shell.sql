-- What an app's fog.yaml declares about its place in fog's own pages
-- (fog-shell/1, docs/shell-contract.md), as JSON; '' is none. Recorded at
-- each deploy, like compute.
ALTER TABLE apps ADD COLUMN shell TEXT NOT NULL DEFAULT '';
