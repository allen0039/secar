-- Deterministic push rules and an audit trail of every rule evaluation.

CREATE TABLE push_rules (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    priority INTEGER NOT NULL DEFAULT 100,
    conditions_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    target TEXT NOT NULL,
    save_path TEXT,
    auto_apply BOOLEAN NOT NULL DEFAULT FALSE,
    notify_telegram BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX push_rules_order_idx ON push_rules (enabled, priority, id);

CREATE TABLE push_rule_runs (
    id TEXT PRIMARY KEY,
    rule_id TEXT NOT NULL REFERENCES push_rules(id) ON DELETE CASCADE,
    movie_id TEXT NOT NULL REFERENCES movies(id) ON DELETE CASCADE,
    resource_id TEXT NOT NULL REFERENCES resources(id) ON DELETE CASCADE,
    matched BOOLEAN NOT NULL,
    reasons_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    action TEXT NOT NULL,
    delivery_job_id TEXT,
    error_text TEXT,
    created_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX push_rule_runs_created_idx ON push_rule_runs (created_at DESC);
CREATE INDEX push_rule_runs_movie_idx ON push_rule_runs (movie_id, created_at DESC);
