-- Separate a run that intentionally scanned every library (library_ids_json is
-- empty) from a legacy row whose scope was never recorded. Old rows keep the
-- default false and must never be treated as a complete baseline.
ALTER TABLE emby_sync_runs ADD COLUMN IF NOT EXISTS library_scope_known BOOLEAN NOT NULL DEFAULT false;
