-- Phase 2 subscription engine: A single-movie tracking, B entity tracking and
-- C resource-pool rules share one lifecycle. Every column is added with a
-- default so existing rows keep their previous behaviour.

ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS target_type TEXT NOT NULL DEFAULT 'source';
ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS target_value TEXT NOT NULL DEFAULT '';
ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS delivery_target TEXT NOT NULL DEFAULT 'auto';
ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS save_path TEXT NOT NULL DEFAULT '';
ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS skip_emby_existing BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS include_keywords_json JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS exclude_keywords_json JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS forums_json JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS sources_json JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS min_size_bytes BIGINT NOT NULL DEFAULT 0;
ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS max_size_bytes BIGINT NOT NULL DEFAULT 0;
ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS required_tier SMALLINT NOT NULL DEFAULT 0;
ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS upgrade_enabled BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS upgrade_cutoff_tier SMALLINT NOT NULL DEFAULT 4;
ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS upgrade_cleanup_mode TEXT NOT NULL DEFAULT 'confirm';
ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS delay_hours INTEGER NOT NULL DEFAULT 0;

ALTER TABLE subscription_items ADD COLUMN IF NOT EXISTS code TEXT NOT NULL DEFAULT '';
ALTER TABLE subscription_items ADD COLUMN IF NOT EXISTS delivery_job_id TEXT REFERENCES delivery_jobs(id) ON DELETE SET NULL;
ALTER TABLE subscription_items ADD COLUMN IF NOT EXISTS current_tier SMALLINT NOT NULL DEFAULT 0;
ALTER TABLE subscription_items ADD COLUMN IF NOT EXISTS desired_tier SMALLINT NOT NULL DEFAULT 0;
ALTER TABLE subscription_items ADD COLUMN IF NOT EXISTS eligible_at TIMESTAMPTZ;
ALTER TABLE subscription_items ADD COLUMN IF NOT EXISTS emby_item_ids_json JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE subscription_items ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT now();

CREATE INDEX IF NOT EXISTS subscription_items_state_code_idx
    ON subscription_items (state, upper(btrim(code)));
CREATE INDEX IF NOT EXISTS subscription_items_code_idx
    ON subscription_items (upper(btrim(code))) WHERE btrim(code) <> '';
CREATE INDEX IF NOT EXISTS subscriptions_kind_enabled_idx
    ON subscriptions (enabled, kind);
