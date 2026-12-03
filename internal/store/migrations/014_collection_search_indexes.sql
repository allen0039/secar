-- Resource-pool search spans 150k+ imported posts. Trigram indexes keep
-- title/author/body searches and movie-code lookups interactive.
SELECT pg_advisory_xact_lock(hashtextextended('mgb-light:pg_trgm', 0));
CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;

CREATE INDEX content_posts_search_trgm_idx
    ON content_posts USING GIN ((
        lower(
            coalesce(title, '') || ' ' ||
            coalesce(author, '') || ' ' ||
            coalesce(body_text, '') || ' ' ||
            coalesce(metadata_json->>'forum_name', '') || ' ' ||
            coalesce(metadata_json->>'forum_type', '') || ' ' ||
            coalesce(metadata_json->>'thread_type', '') || ' ' ||
            CASE source_id
                WHEN 'agaghhh' THEN '1080'
                WHEN 'sehuatang' THEN '色花堂'
                WHEN 'momo' THEN 'MOMO'
                ELSE source_id
            END
        )
    ) public.gin_trgm_ops);

CREATE INDEX content_posts_forum_fetched_idx
    ON content_posts (source_id, forum_id, fetched_at DESC);

CREATE INDEX resources_asset_post_idx
    ON resources (asset_type, post_id);

CREATE INDEX movies_code_search_trgm_idx
    ON movies USING GIN ((lower(coalesce(normalized_code, ''))) public.gin_trgm_ops);
