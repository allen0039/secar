-- Emby library monitoring: item snapshot fields, changelog and sync counters.

ALTER TABLE emby_items ADD COLUMN IF NOT EXISTS library_id TEXT NOT NULL DEFAULT '';
ALTER TABLE emby_items ADD COLUMN IF NOT EXISTS media_sources_json JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE emby_items ADD COLUMN IF NOT EXISTS tags_json JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE emby_items ADD COLUMN IF NOT EXISTS genres_json JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE emby_items ADD COLUMN IF NOT EXISTS version_tier INTEGER NOT NULL DEFAULT 0;
ALTER TABLE emby_items ADD COLUMN IF NOT EXISTS version_profile_json JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE emby_items ADD COLUMN IF NOT EXISTS is_strm BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE emby_items ADD COLUMN IF NOT EXISTS file_size BIGINT NOT NULL DEFAULT 0;
ALTER TABLE emby_items ADD COLUMN IF NOT EXISTS content_fingerprint TEXT NOT NULL DEFAULT '';
ALTER TABLE emby_items ADD COLUMN IF NOT EXISTS status TEXT NOT NULL DEFAULT 'active';
ALTER TABLE emby_items ADD COLUMN IF NOT EXISTS removed_at TIMESTAMPTZ;
ALTER TABLE emby_items ADD COLUMN IF NOT EXISTS removal_cause TEXT NOT NULL DEFAULT '';
ALTER TABLE emby_items ADD COLUMN IF NOT EXISTS last_sync_run_id TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS emby_items_status_movie_idx ON emby_items (status, movie_id);
CREATE INDEX IF NOT EXISTS emby_items_library_idx ON emby_items (library_id);

CREATE TABLE IF NOT EXISTS emby_events (
    id TEXT PRIMARY KEY,
    emby_id TEXT NOT NULL DEFAULT '',
    movie_id TEXT,
    code TEXT,
    event_type TEXT NOT NULL,
    source TEXT NOT NULL DEFAULT '',
    cause TEXT NOT NULL DEFAULT '',
    path TEXT,
    old_tier INTEGER NOT NULL DEFAULT 0,
    new_tier INTEGER NOT NULL DEFAULT 0,
    details_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS emby_events_created_idx ON emby_events (created_at DESC);
CREATE INDEX IF NOT EXISTS emby_events_movie_idx ON emby_events (movie_id, created_at DESC);
CREATE INDEX IF NOT EXISTS emby_events_emby_idx ON emby_events (emby_id, created_at DESC);

ALTER TABLE emby_sync_runs ADD COLUMN IF NOT EXISTS added_items INTEGER NOT NULL DEFAULT 0;
ALTER TABLE emby_sync_runs ADD COLUMN IF NOT EXISTS updated_items INTEGER NOT NULL DEFAULT 0;
ALTER TABLE emby_sync_runs ADD COLUMN IF NOT EXISTS removed_items INTEGER NOT NULL DEFAULT 0;
