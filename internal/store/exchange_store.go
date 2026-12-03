package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"mgb-light/internal/domain"
)

// ExportExchange returns a bounded, portable snapshot. It is intentionally not
// wired into list endpoints because it contains decrypted resource URIs and can
// contain torrent payloads when includePayload is true.
func (s *Store) ExportExchange(ctx context.Context, movieID, sourceID string, limit int, includePayload bool) (*domain.ExchangeBundle, error) {
	if limit <= 0 {
		limit = 5000
	}
	maxLimit := 50000
	if strings.TrimSpace(sourceID) != "" {
		maxLimit = 500000
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	movieID = strings.TrimSpace(movieID)
	sourceID = strings.TrimSpace(sourceID)
	if strings.EqualFold(sourceID, "x1080") {
		sourceID = "agaghhh"
	}
	args := []any{}
	add := func(value any) string {
		args = append(args, value)
		return "$" + strconv.Itoa(len(args))
	}
	where := []string{}
	if movieID != "" {
		where = append(where, "r.movie_id = "+add(movieID))
	}
	if sourceID != "" {
		source := add(sourceID)
		where = append(where, "(r.source_id = "+source+" OR p.source_id = "+source+")")
	} else if movieID == "" {
		where = append(where, "r.movie_id IS NOT NULL")
	}
	args = append(args, limit)
	whereSQL := "WHERE " + strings.Join(where, " AND ")
	rows, err := s.db.QueryContext(ctx, `
		SELECT r.id, r.source_id, coalesce(r.post_id,''), coalesce(r.movie_id,''), r.asset_type,
			r.uri_hash, coalesce(r.infohash,''), coalesce(r.ed2k_hash,''), coalesce(r.torrent_sha1,''),
			coalesce(r.name,''), coalesce(r.size_bytes,0), coalesce(r.quality_json,'[]'::jsonb)::text,
			coalesce(r.subtitle_json,'[]'::jsonb)::text, coalesce(r.published_at,''),
			coalesce(r.metadata_json,'{}'::jsonb)::text, r.created_at,
			coalesce(p.body_text,'')
		FROM resources r LEFT JOIN content_posts p ON p.id = r.post_id
		`+whereSQL+`
		ORDER BY r.created_at DESC, r.id LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	bundle := &domain.ExchangeBundle{
		Format:     domain.ExchangeFormat,
		ExportedAt: now(),
		Movies:     []domain.Movie{},
		Posts:      []domain.ExchangePost{},
		Resources:  []domain.ExchangeResource{},
	}
	movieIDs := map[string]bool{}
	postIDs := map[string]bool{}
	// A source export includes image-only posts that have no resource rows.
	if sourceID != "" {
		posts, postErr := s.contentPostsBySource(ctx, sourceID, 200000)
		if postErr != nil {
			rows.Close()
			return nil, postErr
		}
		for _, post := range posts {
			postIDs[post.ID] = true
			bundle.Posts = append(bundle.Posts, exchangePost(post))
		}
	}
	// Read the whole resource list first, then close the cursor before the
	// per-resource ResourceURI/LoadResourcePayload lookups. Interleaving them
	// would take a second pooled connection per row while the first is held.
	resources := []domain.Resource{}
	for rows.Next() {
		var resource domain.Resource
		if err := scanResourceRow(rows, &resource); err != nil {
			rows.Close()
			return nil, err
		}
		resources = append(resources, resource)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, resource := range resources {
		uri, err := s.ResourceURI(ctx, resource.ID)
		if err != nil {
			return nil, err
		}
		exported := domain.ExchangeResource{Resource: resource, URI: uri}
		if includePayload {
			payload, payloadErr := s.LoadResourcePayload(ctx, resource.ID)
			if payloadErr == nil && payload != nil {
				exported.PayloadBase64 = base64.StdEncoding.EncodeToString(payload.Data)
				exported.PayloadName = payload.FileName
				exported.PayloadMIME = payload.MIMEType
				exported.PayloadSHA256 = payload.SHA256
			} else if payloadErr != nil && !errors.Is(payloadErr, ErrNotFound) {
				return nil, payloadErr
			}
		}
		bundle.Resources = append(bundle.Resources, exported)
		movieIDs[resource.MovieID] = true
		if resource.PostID != "" && !postIDs[resource.PostID] {
			postIDs[resource.PostID] = true
			post, postErr := s.contentPostByID(ctx, resource.PostID)
			if postErr == nil {
				bundle.Posts = append(bundle.Posts, exchangePost(*post))
			} else if !errors.Is(postErr, ErrNotFound) {
				return nil, postErr
			}
		}
	}
	if movieID != "" {
		movieIDs[movieID] = true
	}
	for id := range movieIDs {
		if id == "" {
			continue
		}
		movie, movieErr := s.MovieByID(ctx, id)
		if movieErr == nil {
			bundle.Movies = append(bundle.Movies, *movie)
		} else if !errors.Is(movieErr, ErrNotFound) {
			return nil, movieErr
		}
	}
	return bundle, nil
}

func (s *Store) contentPostByID(ctx context.Context, id string) (*domain.ContentPost, error) {
	var post domain.ContentPost
	var forumID, author, published, body, warningsJSON, metadataJSON string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, source_id, external_id, coalesce(forum_id,''), title, url,
			coalesce(author,''), coalesce(published_at,''), coalesce(body_text,''),
			content_hash, coalesce(parse_warnings_json,'[]'::jsonb)::text,
			coalesce(metadata_json,'{}'::jsonb)::text, fetched_at
		FROM content_posts WHERE id = $1`, id,
	).Scan(&post.ID, &post.SourceID, &post.ExternalID, &forumID, &post.Title, &post.URL,
		&author, &published, &body, &post.ContentHash, &warningsJSON, &metadataJSON, &post.FetchedAt)
	if err != nil {
		return nil, mapError(err)
	}
	post.ForumID = forumID
	post.Author = author
	post.PublishedAt = published
	post.BodyText = body
	_ = json.Unmarshal([]byte(warningsJSON), &post.ParseWarnings)
	decodeContentPostMetadata(metadataJSON, &post)
	return &post, nil
}

func exchangePost(post domain.ContentPost) domain.ExchangePost {
	return domain.ExchangePost{
		ID: post.ID, SourceID: post.SourceID, ExternalID: post.ExternalID,
		ForumID: post.ForumID, Title: post.Title, URL: post.URL, Author: post.Author,
		PublishedAt: post.PublishedAt, Images: post.Images, BodyText: post.BodyText,
		ParseWarnings: post.ParseWarnings, Metadata: post.Metadata,
	}
}

func (s *Store) contentPostsBySource(ctx context.Context, sourceID string, limit int) ([]domain.ContentPost, error) {
	if limit <= 0 || limit > 200000 {
		limit = 200000
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, source_id, external_id, coalesce(forum_id,''), title, url,
			coalesce(author,''), coalesce(published_at,''), coalesce(body_text,''),
			content_hash, coalesce(parse_warnings_json,'[]'::jsonb)::text,
			coalesce(metadata_json,'{}'::jsonb)::text, fetched_at
		FROM content_posts WHERE source_id = $1
		ORDER BY fetched_at DESC, id LIMIT $2`, sourceID, limit)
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
