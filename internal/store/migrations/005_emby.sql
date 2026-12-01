-- Emby library index and sync audit.

CREATE TABLE emby_items (
    id TEXT PRIMARY KEY,
    emby_id TEXT NOT NULL,
    name TEXT NOT NULL,
    path TEXT,
    code TEXT,
    movie_id TEXT REFERENCES movies(id) ON DELETE SET NULL,
    provider_ids_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    production_year INTEGER,
    premiere_date TEXT,
    date_created TEXT,
    last_seen_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    UNIQUE (emby_id)
);
CREATE INDEX emby_items_movie_idx ON emby_items (movie_id);
CREATE INDEX emby_items_code_idx ON emby_items (upper(btrim(code))) WHERE code IS NOT NULL;

CREATE TABLE emby_sync_runs (
    id TEXT PRIMARY KEY,
    status TEXT NOT NULL,
    scanned INTEGER NOT NULL DEFAULT 0,
    matched INTEGER NOT NULL DEFAULT 0,
    created_movies INTEGER NOT NULL DEFAULT 0,
    error_text TEXT,
    started_at TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ
);
CREATE INDEX emby_sync_runs_started_idx ON emby_sync_runs (started_at DESC);
