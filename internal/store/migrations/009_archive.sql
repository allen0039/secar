-- Automatic archive extraction: watch folders plus an audit trail of every
-- attempt. Passwords are never stored in this table; they come from encrypted
-- settings or environment configuration.

CREATE TABLE archive_rules (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    watch_path TEXT NOT NULL,
    output_path TEXT NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    min_age_seconds INTEGER NOT NULL DEFAULT 120,
    delete_after_ok BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX archive_rules_enabled_idx ON archive_rules (enabled, id);

CREATE TABLE archive_runs (
    id TEXT PRIMARY KEY,
    rule_id TEXT REFERENCES archive_rules(id) ON DELETE SET NULL,
    rule_name TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    scanned INTEGER NOT NULL DEFAULT 0,
    extracted INTEGER NOT NULL DEFAULT 0,
    failed INTEGER NOT NULL DEFAULT 0,
    bytes_total BIGINT NOT NULL DEFAULT 0,
    error_kind TEXT NOT NULL DEFAULT '',
    error_text TEXT NOT NULL DEFAULT '',
    detail_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    started_at TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ
);
CREATE INDEX archive_runs_started_idx ON archive_runs (started_at DESC);
CREATE INDEX archive_runs_rule_idx ON archive_runs (rule_id, started_at DESC);

-- One row per archive file already processed. The fingerprint includes size and
-- mtime, so a re-downloaded file is extracted again while an unchanged archive
-- is skipped on every later pass.
CREATE TABLE archive_processed (
    fingerprint TEXT PRIMARY KEY,
    path TEXT NOT NULL,
    rule_id TEXT NOT NULL DEFAULT '',
    size_bytes BIGINT NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT 'extracted',
    error_kind TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX archive_processed_path_idx ON archive_processed (path);
