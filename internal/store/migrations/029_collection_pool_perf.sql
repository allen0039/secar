-- Resource-pool read path: replace oversized/duplicate indexes with the exact
-- shapes the pool list, filters and stats ask for, and persist the summary
-- snapshot so a container restart can answer instantly.
--
-- The migration runner executes this file inside a single transaction using the
-- simple protocol, so there is deliberately no BEGIN/COMMIT and no
-- CONCURRENTLY here. Everything below is metadata-only or an index/table build;
-- nothing rewrites or scans the whole content_posts table.

-- (source_id, published_at DESC) is never used: the "published" sort orders by
-- nullif(btrim(published_at), '') DESC NULLS LAST, id, a different expression.
DROP INDEX IF EXISTS content_posts_published_idx;

-- The trigram search index no longer includes body_text (long post bodies are
-- not searched), which keeps the GIN index a fraction of its previous size.
DROP INDEX IF EXISTS content_posts_search_trgm_idx;
CREATE INDEX content_posts_search_trgm_idx
    ON content_posts USING GIN ((
        lower(
            coalesce(title, '') || ' ' ||
            coalesce(author, '') || ' ' ||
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

-- Global pool default order: WHERE source_id IN ('sehuatang','agaghhh')
-- ORDER BY fetched_at DESC, id LIMIT n.
CREATE INDEX IF NOT EXISTS content_posts_pool_fetched_idx
    ON content_posts (fetched_at DESC, id)
    WHERE source_id IN ('sehuatang', 'agaghhh');

-- Single-source and single-forum orders gain the trailing id tie-breaker the
-- list query orders by, so the old duplicate indexes are replaced outright.
DROP INDEX IF EXISTS content_posts_fetched_idx;
CREATE INDEX content_posts_fetched_idx
    ON content_posts (source_id, fetched_at DESC, id);

DROP INDEX IF EXISTS content_posts_forum_fetched_idx;
CREATE INDEX content_posts_forum_fetched_idx
    ON content_posts (source_id, forum_id, fetched_at DESC, id);

-- Global pool "published" order, matching collectionPostOrder("published").
CREATE INDEX IF NOT EXISTS content_posts_pool_published_idx
    ON content_posts (nullif(btrim(published_at), '') DESC NULLS LAST, id)
    WHERE source_id IN ('sehuatang', 'agaghhh');

-- Posts that carry images. Serves the image-only list and the index-only
-- count(*) for the 图文帖 stat without detoasting JSONB. The CASE guard is
-- required: Postgres may evaluate both branches of an AND, so an unguarded
-- jsonb_array_length() would error on a non-array images value.
CREATE INDEX IF NOT EXISTS content_posts_pool_images_fetched_idx
    ON content_posts (fetched_at DESC, id)
    WHERE source_id IN ('sehuatang', 'agaghhh')
      AND (CASE WHEN jsonb_typeof(metadata_json -> 'images') = 'array'
                THEN jsonb_array_length(metadata_json -> 'images') > 0
                ELSE false END);

-- Import anomaly sampling: GetImportJob reads WHERE job_id = $1 AND
-- reason = 'no_usable_links' ORDER BY row_number LIMIT n.
CREATE INDEX IF NOT EXISTS import_items_no_usable_links_idx
    ON import_items (job_id, row_number)
    WHERE reason = 'no_usable_links';

-- Persisted summary snapshot (plain JSONB). The settings table cannot be used
-- because SaveSetting requires an encryption box.
CREATE TABLE IF NOT EXISTS collection_summary_cache (
    cache_key    TEXT PRIMARY KEY,
    payload_json JSONB NOT NULL,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
