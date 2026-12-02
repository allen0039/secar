-- Recurring forum capture. A plan stores the exact capture scope and the
-- scheduler writes one run row per attempt so the UI can show real history
-- across process restarts.

CREATE TABLE collection_plans (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    source_id TEXT NOT NULL DEFAULT 'sehuatang',
    forum_id TEXT NOT NULL,
    type_id TEXT NOT NULL DEFAULT '',
    start_page INTEGER NOT NULL DEFAULT 1,
    end_page INTEGER NOT NULL DEFAULT 1,
    interval_minutes INTEGER NOT NULL DEFAULT 360,
    include_keywords_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    exclude_keywords_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    last_status TEXT NOT NULL DEFAULT 'pending',
    last_error TEXT NOT NULL DEFAULT '',
    last_posts INTEGER NOT NULL DEFAULT 0,
    last_resources INTEGER NOT NULL DEFAULT 0,
    last_run_at TIMESTAMPTZ,
    next_run_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX collection_plans_due_idx
    ON collection_plans (enabled, next_run_at);

CREATE TABLE collection_plan_runs (
    id TEXT PRIMARY KEY,
    plan_id TEXT NOT NULL REFERENCES collection_plans(id) ON DELETE CASCADE,
    status TEXT NOT NULL,
    forum_id TEXT NOT NULL DEFAULT '',
    type_id TEXT NOT NULL DEFAULT '',
    start_page INTEGER NOT NULL DEFAULT 1,
    end_page INTEGER NOT NULL DEFAULT 1,
    posts INTEGER NOT NULL DEFAULT 0,
    resources INTEGER NOT NULL DEFAULT 0,
    skipped INTEGER NOT NULL DEFAULT 0,
    error_text TEXT NOT NULL DEFAULT '',
    started_at TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ
);
CREATE INDEX collection_plan_runs_plan_idx
    ON collection_plan_runs (plan_id, started_at DESC);
