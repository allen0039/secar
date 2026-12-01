-- Explicit delivery retry: the 3-attempt budget applies per round, and every
-- explicit retry starts a new round without deleting attempt history.

ALTER TABLE delivery_jobs ADD COLUMN retry_round INTEGER NOT NULL DEFAULT 0;

ALTER TABLE delivery_attempts ADD COLUMN retry_round INTEGER NOT NULL DEFAULT 0;

ALTER TABLE delivery_attempts DROP CONSTRAINT delivery_attempts_job_id_attempt_no_key;

ALTER TABLE delivery_attempts
    ADD CONSTRAINT delivery_attempts_job_round_attempt_key
    UNIQUE (job_id, retry_round, attempt_no);

CREATE INDEX delivery_attempts_round_idx
    ON delivery_attempts (job_id, retry_round, attempt_no);
