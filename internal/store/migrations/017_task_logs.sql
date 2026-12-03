CREATE TABLE task_logs (
    id TEXT PRIMARY KEY,
    finished_at TIMESTAMPTZ NOT NULL,
    summary JSONB NOT NULL,
    timeline JSONB NOT NULL
);

CREATE INDEX task_logs_finished_idx ON task_logs (finished_at DESC, id DESC);
