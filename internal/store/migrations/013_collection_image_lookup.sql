-- Resource-pool image proxying checks that a requested URL belongs to a
-- captured post. Imported 1080/MOMO exports can contain hundreds of thousands
-- of posts, so keep that allowlist lookup indexed.
CREATE INDEX content_posts_images_gin_idx
    ON content_posts USING GIN ((metadata_json -> 'images'));
