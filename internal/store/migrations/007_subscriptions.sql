-- Source subscriptions with an explicit first-run state machine:
-- new -> baseline/watch, backfill -> watch, watch -> watch, paused.

CREATE TABLE subscriptions (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    kind TEXT NOT NULL,
    source_id TEXT NOT NULL,
    query TEXT NOT NULL DEFAULT '',
    conditions_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    interval_minutes INTEGER NOT NULL DEFAULT 60,
    initial_mode TEXT NOT NULL DEFAULT 'watch',
    max_pages INTEGER NOT NULL DEFAULT 1,
    auto_push BOOLEAN NOT NULL DEFAULT FALSE,
    notify_telegram BOOLEAN NOT NULL DEFAULT FALSE,
    state TEXT NOT NULL DEFAULT 'new',
    cursor_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    last_run_at TIMESTAMPTZ,
    next_run_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX subscriptions_due_idx ON subscriptions (enabled, next_run_at);

CREATE TABLE subscription_runs (
    id TEXT PRIMARY KEY,
    subscription_id TEXT NOT NULL REFERENCES subscriptions(id) ON DELETE CASCADE,
    status TEXT NOT NULL,
    scanned INTEGER NOT NULL DEFAULT 0,
    matched INTEGER NOT NULL DEFAULT 0,
    new_items INTEGER NOT NULL DEFAULT 0,
    pushed INTEGER NOT NULL DEFAULT 0,
    error_text TEXT,
    started_at TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ
);
CREATE INDEX subscription_runs_started_idx
    ON subscription_runs (subscription_id, started_at DESC);

CREATE TABLE subscription_items (
    subscription_id TEXT NOT NULL REFERENCES subscriptions(id) ON DELETE CASCADE,
    item_key TEXT NOT NULL,
    movie_id TEXT REFERENCES movies(id) ON DELETE CASCADE,
    resource_id TEXT REFERENCES resources(id) ON DELETE SET NULL,
    state TEXT NOT NULL,
    first_seen_at TIMESTAMPTZ NOT NULL,
    last_seen_at TIMESTAMPTZ NOT NULL,
    metadata_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    PRIMARY KEY (subscription_id, item_key)
);
CREATE INDEX subscription_items_movie_idx ON subscription_items (movie_id);
