-- Record which libraries each Emby reconciliation scanned. A later run whose
-- scope differs must defer removal detection instead of treating the removed
-- libraries as user deletions.
ALTER TABLE emby_sync_runs ADD COLUMN IF NOT EXISTS library_ids_json JSONB NOT NULL DEFAULT '[]'::jsonb;
