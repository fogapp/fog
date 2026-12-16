-- What each backup added that no earlier one held: the churn that becomes
-- next week's offsite upload and, once superseded, its hidden-but-billed
-- copies. A Drive snapshot's is by folder (JSON object, folder -> bytes,
-- uncompressed); an app backup's is one figure, as stored.
ALTER TABLE file_snapshots ADD COLUMN churn TEXT NOT NULL DEFAULT '';
ALTER TABLE backups ADD COLUMN store_new_bytes INTEGER NOT NULL DEFAULT 0;
