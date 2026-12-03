DROP INDEX content_posts_search_trgm_idx;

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
                WHEN 'agaghhh' THEN 'x1080'
                WHEN 'sehuatang' THEN '色花堂'
                ELSE source_id
            END
        )
    ) public.gin_trgm_ops);
