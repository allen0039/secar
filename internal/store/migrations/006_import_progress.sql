-- Separate the analyzed row count from the applied row count. Large imports
-- publish progress after each batch, so rows_total now means "rows processed"
-- while rows_analyzed keeps the first-pass total used for percentage display.

ALTER TABLE import_jobs
    ADD COLUMN rows_analyzed INTEGER NOT NULL DEFAULT 0;

UPDATE import_jobs
SET rows_analyzed = rows_total
WHERE rows_analyzed = 0 AND rows_total > 0;
