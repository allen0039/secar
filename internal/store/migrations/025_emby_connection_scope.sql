-- A completed run is only a deletion baseline for the same Emby connection
-- (URL, credentials and user). The fingerprint is a one-way hash; it never
-- stores the URL or API key itself.
ALTER TABLE emby_sync_runs ADD COLUMN IF NOT EXISTS connection_fingerprint TEXT NOT NULL DEFAULT '';

-- Each row records which connection last observed it. Removal candidates must
-- have been seen by the current connection, so items belonging to an old
-- server or account are never treated as user deletions by a new one.
ALTER TABLE emby_items ADD COLUMN IF NOT EXISTS connection_fingerprint TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS emby_items_connection_status_idx
	ON emby_items (status, connection_fingerprint);
