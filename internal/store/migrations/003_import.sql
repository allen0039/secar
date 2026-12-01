-- Bulk import pipeline (MOMO CSV compatibility).
--
-- resources.metadata_json holds import provenance that has no dedicated
-- column: forum labels, source page keys, collection markers, and alternate
-- movie links for the rare infohash shared by two productions.

ALTER TABLE resources
    ADD COLUMN metadata_json JSONB NOT NULL DEFAULT '{}'::jsonb;

CREATE TABLE import_jobs (
    id TEXT PRIMARY KEY,
    kind TEXT NOT NULL,
    file_name TEXT NOT NULL,
    status TEXT NOT NULL,
    rows_total INTEGER NOT NULL DEFAULT 0,
    posts_created INTEGER NOT NULL DEFAULT 0,
    posts_updated INTEGER NOT NULL DEFAULT 0,
    movies_created INTEGER NOT NULL DEFAULT 0,
    movies_updated INTEGER NOT NULL DEFAULT 0,
    resources_created INTEGER NOT NULL DEFAULT 0,
    resources_skipped INTEGER NOT NULL DEFAULT 0,
    size_bytes_total BIGINT NOT NULL DEFAULT 0,
    skipped_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    degraded_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    error TEXT,
    started_at TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ
);
CREATE INDEX import_jobs_started_idx ON import_jobs (started_at DESC);

CREATE TABLE import_items (
    job_id TEXT NOT NULL REFERENCES import_jobs(id) ON DELETE CASCADE,
    row_number INTEGER NOT NULL,
    outcome TEXT NOT NULL,
    reason TEXT,
    movie_id TEXT,
    resource_id TEXT,
    external_id TEXT,
    PRIMARY KEY (job_id, row_number)
);
CREATE INDEX import_items_outcome_idx ON import_items (job_id, outcome);
