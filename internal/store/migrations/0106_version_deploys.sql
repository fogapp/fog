-- The deploy that put each version live, so the Updates tab can show that
-- deploy's output beside the version. NULL for versions recorded before
-- this column, and once the deploy row itself has been pruned.
ALTER TABLE app_versions ADD COLUMN deploy_id INTEGER REFERENCES deploys(id) ON DELETE SET NULL;
