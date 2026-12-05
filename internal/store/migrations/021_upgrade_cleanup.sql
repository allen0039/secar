-- Phase 3 Emby closed-loop upgrade cleanup queue. Each row snapshots both
-- versions so the cleanup executor can verify the new version is active in
-- Emby before deleting anything, and records a per-layer audit report.

CREATE TABLE IF NOT EXISTS upgrade_cleanups (
    id TEXT PRIMARY KEY,
    subscription_id TEXT REFERENCES subscriptions(id) ON DELETE SET NULL,
    subscription_item_key TEXT NOT NULL DEFAULT '',
    movie_id TEXT REFERENCES movies(id) ON DELETE CASCADE,
    code TEXT NOT NULL DEFAULT '',
    old_tier SMALLINT NOT NULL DEFAULT 0,
    new_tier SMALLINT NOT NULL DEFAULT 0,
    old_resource_id TEXT REFERENCES resources(id) ON DELETE SET NULL,
    new_resource_id TEXT REFERENCES resources(id) ON DELETE SET NULL,
    old_delivery_job_id TEXT REFERENCES delivery_jobs(id) ON DELETE SET NULL,
    new_delivery_job_id TEXT REFERENCES delivery_jobs(id) ON DELETE SET NULL,
    old_emby_ids_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    new_emby_ids_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    old_emby_paths_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    new_emby_paths_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    old_cd2_path TEXT NOT NULL DEFAULT '',
    new_cd2_path TEXT NOT NULL DEFAULT '',
    old_qb_hash TEXT NOT NULL DEFAULT '',
    mode TEXT NOT NULL DEFAULT 'default',
    status TEXT NOT NULL DEFAULT 'waiting_emby',
    cleanup_report_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    error_text TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    verified_at TIMESTAMPTZ,
    executed_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS upgrade_cleanups_status_idx
    ON upgrade_cleanups (status, updated_at DESC);
CREATE INDEX IF NOT EXISTS upgrade_cleanups_movie_status_idx
    ON upgrade_cleanups (movie_id, status);
