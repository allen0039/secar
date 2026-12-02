package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"mgb-light/internal/domain"
)

func (s *Store) RecentContentPosts(ctx context.Context, sourceID string, limit int) ([]domain.ContentPost, error) {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return []domain.ContentPost{}, nil
	}
	if limit <= 0 || limit > 500 {
		limit = 30
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, source_id, external_id, coalesce(forum_id,''), title, url,
			coalesce(author,''), coalesce(published_at,''), coalesce(body_text,''),
			content_hash, coalesce(parse_warnings_json,'[]'::jsonb)::text,
			coalesce(metadata_json,'{}'::jsonb)::text, fetched_at
		FROM content_posts
		WHERE source_id = $1
		ORDER BY fetched_at DESC, id
		LIMIT $2`, sourceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	posts := []domain.ContentPost{}
	for rows.Next() {
		var post domain.ContentPost
		var forumID, author, published, body, warningsJSON, metadataJSON string
		if err := rows.Scan(
			&post.ID, &post.SourceID, &post.ExternalID, &forumID, &post.Title, &post.URL,
			&author, &published, &body, &post.ContentHash, &warningsJSON, &metadataJSON, &post.FetchedAt,
		); err != nil {
			return nil, err
		}
		post.ForumID = forumID
		post.Author = author
		post.PublishedAt = published
		post.BodyText = body
		_ = json.Unmarshal([]byte(warningsJSON), &post.ParseWarnings)
		decodeContentPostMetadata(metadataJSON, &post)
		posts = append(posts, post)
	}
	return posts, rows.Err()
}

func (s *Store) ResourcesForPost(ctx context.Context, postID string) ([]domain.Resource, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT r.id, r.source_id, coalesce(r.post_id,''), coalesce(r.movie_id,''), r.asset_type,
			r.uri_hash, coalesce(r.infohash,''), coalesce(r.ed2k_hash,''), coalesce(r.torrent_sha1,''),
			coalesce(r.name,''), coalesce(r.size_bytes,0), coalesce(r.quality_json,'[]'::jsonb)::text,
			coalesce(r.subtitle_json,'[]'::jsonb)::text, coalesce(r.published_at,''),
			coalesce(r.metadata_json,'{}'::jsonb)::text, r.created_at,
			coalesce(p.body_text,'')
		FROM resources r
		LEFT JOIN resource_posts rp ON rp.resource_id = r.id AND rp.post_id = $1
		LEFT JOIN content_posts p ON p.id = r.post_id
		WHERE r.post_id = $1 OR rp.post_id = $1
		ORDER BY r.created_at, r.id`, postID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	resources := []domain.Resource{}
	for rows.Next() {
		var resource domain.Resource
		if err := scanResourceRow(rows, &resource); err != nil {
			return nil, err
		}
		resources = append(resources, resource)
	}
	return resources, rows.Err()
}

func (s *Store) CollectionStats(ctx context.Context, sourceID string) (domain.CollectionStats, error) {
	var stats domain.CollectionStats
	var lastCaptured sql.NullTime
	err := s.db.QueryRowContext(ctx, `
		SELECT
			(SELECT count(*) FROM content_posts WHERE source_id = $1),
			(SELECT count(*) FROM resources WHERE source_id = $1),
			(SELECT count(DISTINCT movie_id) FROM resources
				WHERE source_id = $1 AND movie_id IS NOT NULL),
			(SELECT max(fetched_at) FROM content_posts WHERE source_id = $1)
	`, strings.TrimSpace(sourceID)).Scan(
		&stats.Posts, &stats.Resources, &stats.Movies, &lastCaptured,
	)
	if err != nil {
		return stats, err
	}
	if lastCaptured.Valid {
		value := lastCaptured.Time
		stats.LastCapturedAt = &value
	}
	return stats, nil
}

func (s *Store) SourceImageCaptured(ctx context.Context, sourceID, imageURL string) (bool, error) {
	sourceID = strings.TrimSpace(sourceID)
	imageURL = strings.TrimSpace(imageURL)
	if sourceID == "" || imageURL == "" {
		return false, nil
	}
	filter, err := json.Marshal([]string{imageURL})
	if err != nil {
		return false, err
	}
	var exists bool
	err = s.db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM content_posts
			WHERE source_id = $1 AND metadata_json->'images' @> $2::jsonb
		)`, sourceID, string(filter)).Scan(&exists)
	return exists, err
}
