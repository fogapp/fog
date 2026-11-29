-- fog has no compute of its own any more: machines lend their hardware
-- through think, which apps connect to on their Integrations tab
-- (think:docs/transcoding.md). What fog kept of paired machines, the pools
-- it offered apps, who was granted them and what ran goes with it.
DROP TABLE compute_activity;
DROP TABLE compute_grants;
DROP TABLE compute_transcoders;
DROP TABLE compute_join_codes;
DROP TABLE compute_nodes;
ALTER TABLE apps DROP COLUMN compute;
