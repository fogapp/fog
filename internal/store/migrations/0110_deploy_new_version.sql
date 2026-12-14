-- Whether a deploy built a commit other than the one the app was running.
--
-- The deploy tray estimates a deploy's length from the app's earlier ones,
-- and a git app's deploys come in two sizes: a redeploy of the running commit
-- (a changed setting, an update that found nothing new) is the image build
-- answering from its cache, and a new commit is a real build, several times
-- longer. Measured against all of them alike, every deploy of new code ran
-- "longer than usual". Set once the deploy has fetched and knows its commit.
ALTER TABLE deploys ADD COLUMN new_version INTEGER NOT NULL DEFAULT 0;

-- What history can still say: a version whose commit differs from the app's
-- version before it was landed by a deploy that built it.
UPDATE deploys SET new_version = 1 WHERE id IN (
    SELECT v.deploy_id FROM app_versions v
    WHERE v.source = 'git' AND v.deploy_id IS NOT NULL
      AND v.ref != COALESCE((SELECT p.ref FROM app_versions p
                             WHERE p.app_id = v.app_id AND p.id < v.id
                             ORDER BY p.id DESC LIMIT 1), '')
);
