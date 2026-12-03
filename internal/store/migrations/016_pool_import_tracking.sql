ALTER TABLE import_jobs ADD COLUMN tracks_pool_data BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE content_posts ADD COLUMN import_job_id TEXT REFERENCES import_jobs(id);
ALTER TABLE resources ADD COLUMN import_job_id TEXT REFERENCES import_jobs(id);
ALTER TABLE resource_posts ADD COLUMN import_job_id TEXT REFERENCES import_jobs(id);

CREATE INDEX content_posts_import_job_idx ON content_posts (import_job_id) WHERE import_job_id IS NOT NULL;
CREATE INDEX resources_import_job_idx ON resources (import_job_id) WHERE import_job_id IS NOT NULL;
CREATE INDEX resource_posts_import_job_idx ON resource_posts (import_job_id) WHERE import_job_id IS NOT NULL;

CREATE INDEX push_rule_runs_resource_idx ON push_rule_runs (resource_id);
CREATE INDEX subscription_items_resource_idx ON subscription_items (resource_id) WHERE resource_id IS NOT NULL;
