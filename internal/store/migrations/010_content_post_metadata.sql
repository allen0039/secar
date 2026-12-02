ALTER TABLE content_posts
    ADD COLUMN metadata_json JSONB NOT NULL DEFAULT '{}'::jsonb;
