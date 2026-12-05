-- A cleanup snapshot is only meaningful for the Emby connection and library
-- scope that observed it. New rows bind both; legacy rows stay empty and are
-- treated conservatively (visible pending confirmation, never auto-deleted).
ALTER TABLE upgrade_cleanups ADD COLUMN IF NOT EXISTS connection_fingerprint TEXT NOT NULL DEFAULT '';
ALTER TABLE upgrade_cleanups ADD COLUMN IF NOT EXISTS library_ids_json JSONB NOT NULL DEFAULT '[]'::jsonb;
CREATE INDEX IF NOT EXISTS upgrade_cleanups_connection_status_idx
	ON upgrade_cleanups (connection_fingerprint, status);
