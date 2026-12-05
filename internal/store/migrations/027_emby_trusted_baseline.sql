-- A trusted baseline is a complete, non-anomalous scan of one continuous Emby
-- configuration period. config_generation is bumped whenever the operational
-- connection or library scope changes, so switching away and back cannot
-- resurrect an older scan. scope_key is the canonical library-scope identity so
-- readiness is one indexed existence check instead of parsing recent rows.
ALTER TABLE emby_sync_runs ADD COLUMN IF NOT EXISTS config_generation BIGINT NOT NULL DEFAULT 0;
ALTER TABLE emby_sync_runs ADD COLUMN IF NOT EXISTS scope_key TEXT NOT NULL DEFAULT '';
ALTER TABLE emby_sync_runs ADD COLUMN IF NOT EXISTS trusted_baseline BOOLEAN NOT NULL DEFAULT false;

CREATE INDEX IF NOT EXISTS emby_sync_runs_trusted_baseline_idx
	ON emby_sync_runs (connection_fingerprint, config_generation, scope_key)
	WHERE trusted_baseline;
