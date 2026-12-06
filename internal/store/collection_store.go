package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"mgb-light/internal/domain"
)

type CollectionImageOwner struct {
	SourceID string
	PostURL  string
}

type CollectionPostQuery struct {
	SourceIDs    []string
	SourceID     string
	ForumID      string
	Search       string
	ResourceType string
	Status       string
	Sort         string
	Page         int
	PageSize     int
	// SkipCount switches the page to "fetch pageSize+1 rows and report
	// HasMore" mode. The console list uses it because pagination needs only
	// the next-page signal, while callers that need an exact total (exports,
	// external API consumers) keep the default exact count.
	SkipCount bool
	// Lightweight trims body_text to the short list excerpt the console shows.
	// The default keeps the historical 1200-rune excerpt cap; neither response
	// serializes the body, and the authenticated detail endpoint reads it.
	Lightweight bool
	// CursorFetchedAt / CursorID are the keyset position for the default
	// fetched_at DESC, id order. They only take effect together with SkipCount
	// (the console list mode); exact-count and other sort callers keep using
	// Page/OFFSET so their totals stay unchanged.
	CursorFetchedAt *time.Time
	CursorID        string
}

// CollectionPage is one page of pool posts. Total is -1 when the caller asked
// to skip the exact count; HasMore is then authoritative for pagination.
// NextCursorFetchedAt / NextCursorID describe the keyset position of the row
// after the last returned post, for the default fetched_at DESC, id order.
type CollectionPage struct {
	Posts               []domain.ContentPost
	Total               int
	HasMore             bool
	NextCursorFetchedAt *time.Time
	NextCursorID        string
}

type CollectionForumFacet struct {
	SourceID string
	ForumID  string
	Name     string
	Posts    int
}

func (s *Store) RecentContentPosts(ctx context.Context, sourceID string, limit int) ([]domain.ContentPost, error) {
	return s.RecentContentPostsForSources(ctx, []string{sourceID}, limit)
}

func (s *Store) RecentContentPostsForSources(ctx context.Context, sourceIDs []string, limit int) ([]domain.ContentPost, error) {
	filter, args := collectionSourceFilter(sourceIDs)
	if filter == "" {
		return []domain.ContentPost{}, nil
	}
	if limit <= 0 || limit > 500 {
		limit = 30
	}
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, source_id, external_id, coalesce(forum_id,''), title, url,
			coalesce(author,''), coalesce(published_at,''), coalesce(body_text,''),
			content_hash, coalesce(parse_warnings_json,'[]'::jsonb)::text,
			coalesce(metadata_json,'{}'::jsonb)::text, fetched_at
		FROM content_posts
		WHERE source_id IN (`+filter+`)
		ORDER BY fetched_at DESC, id
		LIMIT $`+strconv.Itoa(len(args)), args...)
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

func (s *Store) CollectionPosts(ctx context.Context, query CollectionPostQuery) ([]domain.ContentPost, int, error) {
	page, err := s.CollectionPostsPage(ctx, query)
	if err != nil {
		return nil, 0, err
	}
	return page.Posts, page.Total, nil
}

func (s *Store) CollectionPostsPage(ctx context.Context, query CollectionPostQuery) (CollectionPage, error) {
	empty := CollectionPage{Posts: []domain.ContentPost{}, Total: 0}
	filter, args := collectionSourceFilter(query.SourceIDs)
	if filter == "" {
		return empty, nil
	}
	where := []string{"p.source_id IN (" + filter + ")"}
	add := func(value any) string {
		args = append(args, value)
		return "$" + strconv.Itoa(len(args))
	}
	if value := strings.TrimSpace(query.SourceID); value != "" {
		where = append(where, "p.source_id = "+add(value))
	}
	if value := strings.TrimSpace(query.ForumID); value != "" {
		where = append(where, "p.forum_id = "+add(value))
	}
	resourceType := strings.TrimSpace(query.ResourceType)
	status := strings.TrimSpace(query.Status)
	switch resourceType {
	case "none":
		where = append(where, "NOT "+collectionResourceExists(""))
	case "image":
		where = append(where, collectionPostHasImages())
	case "":
	default:
		where = append(where, collectionResourceExists(" AND r.asset_type = "+add(resourceType)))
	}
	switch status {
	case "resources":
		where = append(where, collectionResourceExists(""))
	case "no-resources":
		where = append(where, "NOT "+collectionResourceExists(""))
	case "image":
		where = append(where, collectionPostHasImages())
	case "external":
		where = append(where, collectionResourceExists(" AND r.asset_type = 'external_link'"))
		where = append(where, "NOT "+collectionResourceExists(" AND r.asset_type <> 'external_link'"))
	case "matched":
		where = append(where, collectionMovieExists())
	case "unmatched":
		where = append(where, "NOT "+collectionMovieExists())
	}
	orderBy := collectionPostOrder(query.Sort)
	pageSize := query.PageSize
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 24
	}
	page := query.Page
	if page <= 0 {
		page = 1
	}
	// Keyset pagination is only defined for the default fetched_at DESC, id
	// order, and only in SkipCount mode (the console list). Exact-count callers
	// and other sort modes keep the Page/OFFSET behaviour they rely on.
	cursorActive := query.SkipCount && collectionDefaultSort(query.Sort) &&
		query.CursorFetchedAt != nil && strings.TrimSpace(query.CursorID) != ""
	if cursorActive {
		// The order mixes directions (fetched_at DESC, id ASC), so a row-value
		// tuple comparison is wrong. The leading fetched_at <= $t is what lets
		// Postgres use (fetched_at DESC, id) as an Index Cond.
		at := add(*query.CursorFetchedAt)
		id := add(strings.TrimSpace(query.CursorID))
		where = append(where, "p.fetched_at <= "+at+" AND (p.fetched_at < "+at+" OR p.id > "+id+")")
	}
	whereSQL := strings.Join(where, " AND ")
	fromSQL := "content_posts p"
	querySQL := "SELECT p.id FROM content_posts p WHERE " + whereSQL
	var prefix string
	if value := strings.TrimSpace(query.Search); value != "" {
		placeholder := add("%" + strings.ToLower(escapeLike(value)) + "%")
		textMatch := `lower(
			coalesce(p.title,'') || ' ' ||
			coalesce(p.author,'') || ' ' ||
			coalesce(p.metadata_json->>'forum_name','') || ' ' ||
			coalesce(p.metadata_json->>'forum_type','') || ' ' ||
			coalesce(p.metadata_json->>'thread_type','') || ' ' ||
			CASE p.source_id
				WHEN 'agaghhh' THEN 'x1080'
				WHEN 'sehuatang' THEN '色花堂'
				ELSE p.source_id
			END
		) LIKE ` + placeholder + ` ESCAPE '\'`
		codeMatch := `p.id IN (
			SELECT r.post_id FROM resources r
			WHERE r.movie_id IN (
				SELECT m.id FROM movies m
				WHERE lower(coalesce(m.normalized_code,'')) LIKE ` + placeholder + ` ESCAPE '\'
			)
			UNION
			SELECT rp.post_id FROM resource_posts rp
			JOIN resources r ON r.id = rp.resource_id
			WHERE r.movie_id IN (
				SELECT m.id FROM movies m
				WHERE lower(coalesce(m.normalized_code,'')) LIKE ` + placeholder + ` ESCAPE '\'
			)
		)`
		prefix = `WITH candidates AS (
			` + querySQL + ` AND (` + textMatch + `)
			UNION
			` + querySQL + ` AND ` + codeMatch + `
		) `
		fromSQL = "candidates c JOIN content_posts p ON p.id = c.id"
		whereSQL = "TRUE"
	}
	total := 0
	if !query.SkipCount {
		if err := s.db.QueryRowContext(ctx,
			prefix+`SELECT count(*) FROM `+fromSQL+` WHERE `+whereSQL, args...).Scan(&total); err != nil {
			return empty, err
		}
	}
	limit := pageSize
	if query.SkipCount {
		// One extra row reveals whether a further page exists without counting
		// the whole filtered set.
		limit = pageSize + 1
	}
	offset := (page - 1) * pageSize
	if cursorActive {
		// Cursor requests always read from the keyset position, never from a
		// page offset.
		offset = 0
	}
	args = append(args, limit, offset)
	// The list only renders an excerpt; selecting the full text (even the old
	// 1200-rune cap) made every page read more body than it can show. The
	// authenticated detail query is the only full-body read.
	bodyExpr := "left(coalesce(p.body_text,''), 1200)"
	if query.Lightweight {
		bodyExpr = "left(coalesce(p.body_text,''), 280)"
	}
	rows, err := s.db.QueryContext(ctx, prefix+`
		SELECT p.id, p.source_id, p.external_id, coalesce(p.forum_id,''), p.title, p.url,
			coalesce(p.author,''), coalesce(p.published_at,''),
			`+bodyExpr+`,
			p.content_hash, coalesce(p.parse_warnings_json,'[]'::jsonb)::text,
			coalesce(p.metadata_json,'{}'::jsonb)::text, p.fetched_at
		FROM `+fromSQL+`
		WHERE `+whereSQL+`
		ORDER BY `+orderBy+`
		LIMIT $`+strconv.Itoa(len(args)-1)+` OFFSET $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return empty, err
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
			return empty, err
		}
		post.ForumID = forumID
		post.Author = author
		post.PublishedAt = published
		post.BodyText = body
		_ = json.Unmarshal([]byte(warningsJSON), &post.ParseWarnings)
		decodeContentPostMetadata(metadataJSON, &post)
		posts = append(posts, post)
	}
	if err := rows.Err(); err != nil {
		return empty, err
	}
	hasMore := false
	if query.SkipCount {
		hasMore = len(posts) > pageSize
		if hasMore {
			posts = posts[:pageSize]
		}
		total = -1
	} else {
		// Exact mode knows the total, so HasMore must be accurate rather than
		// silently false for every non-final page.
		hasMore = page*pageSize < total
	}
	result := CollectionPage{Posts: posts, Total: total, HasMore: hasMore}
	// Publish the keyset position of the next row only for the default order;
	// other sort modes have no cursor contract.
	if hasMore && collectionDefaultSort(query.Sort) && len(posts) > 0 {
		last := posts[len(posts)-1]
		if !last.FetchedAt.IsZero() && last.ID != "" {
			at := last.FetchedAt
			result.NextCursorFetchedAt = &at
			result.NextCursorID = last.ID
		}
	}
	return result, nil
}

func (s *Store) CollectionForumFacets(ctx context.Context, sourceIDs []string) ([]CollectionForumFacet, error) {
	filter, args := collectionSourceFilter(sourceIDs)
	if filter == "" {
		return []CollectionForumFacet{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT source_id, coalesce(forum_id,''),
			coalesce(nullif(metadata_json->>'forum_name',''), nullif(metadata_json->>'forum_type',''), ''),
			count(*)
		FROM content_posts
		WHERE source_id IN (`+filter+`) AND coalesce(forum_id,'') <> ''
		GROUP BY source_id, forum_id, 3
		ORDER BY count(*) DESC, source_id, forum_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	facets := []CollectionForumFacet{}
	for rows.Next() {
		var facet CollectionForumFacet
		if err := rows.Scan(&facet.SourceID, &facet.ForumID, &facet.Name, &facet.Posts); err != nil {
			return nil, err
		}
		facets = append(facets, facet)
	}
	return facets, rows.Err()
}

// ResourcesForPosts loads the resources for a whole page in one query instead
// of one ResourcesForPost call per card. The result is keyed by post id.
func (s *Store) ResourcesForPosts(ctx context.Context, postIDs []string) (map[string][]domain.Resource, error) {
	out := map[string][]domain.Resource{}
	unique := make([]string, 0, len(postIDs))
	seen := map[string]bool{}
	for _, id := range postIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(unique))
	args := make([]any, len(unique))
	for index, id := range unique {
		placeholders[index] = "$" + strconv.Itoa(index+1)
		args[index] = id
	}
	// The list never renders the original post body per resource, and joining
	// it here made every batch read the full text again. Keep only the fields
	// the card and delivery views consume.
	rows, err := s.db.QueryContext(ctx, `
		SELECT links.post_id, r.id, r.source_id, coalesce(r.post_id,''), coalesce(r.movie_id,''),
			r.asset_type, r.uri_hash, coalesce(r.infohash,''), coalesce(r.ed2k_hash,''),
			coalesce(r.torrent_sha1,''), coalesce(r.name,''), coalesce(r.size_bytes,0),
			coalesce(r.quality_json,'[]'::jsonb)::text, coalesce(r.subtitle_json,'[]'::jsonb)::text,
			coalesce(r.published_at,''), coalesce(r.metadata_json,'{}'::jsonb)::text,
			r.created_at
		FROM (
			SELECT post_id, id AS resource_id FROM resources
			WHERE post_id IN (`+strings.Join(placeholders, ",")+`)
			UNION
			SELECT link.post_id, link.resource_id FROM resource_posts link
			WHERE link.post_id IN (`+strings.Join(placeholders, ",")+`)
		) links
		JOIN resources r ON r.id = links.resource_id
		ORDER BY links.post_id, r.created_at, r.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var postID string
		var resource domain.Resource
		var qualityJSON, subtitleJSON, metadataJSON string
		if err := rows.Scan(&postID, &resource.ID, &resource.SourceID, &resource.PostID,
			&resource.MovieID, &resource.AssetType, &resource.URIHash, &resource.Infohash,
			&resource.ED2KHash, &resource.TorrentSHA1, &resource.Name, &resource.SizeBytes,
			&qualityJSON, &subtitleJSON, &resource.PublishedAt, &metadataJSON,
			&resource.CreatedAt); err != nil {
			return nil, err
		}
		resource.Attachment = resource.Name
		_ = json.Unmarshal([]byte(qualityJSON), &resource.Quality)
		_ = json.Unmarshal([]byte(subtitleJSON), &resource.Subtitles)
		if metadataJSON != "" {
			_ = json.Unmarshal([]byte(metadataJSON), &resource.Metadata)
		}
		out[postID] = append(out[postID], resource)
	}
	return out, rows.Err()
}

func (s *Store) ResourcesForPost(ctx context.Context, postID string) ([]domain.Resource, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT r.id, r.source_id, coalesce(r.post_id,''), coalesce(r.movie_id,''), r.asset_type,
			r.uri_hash, coalesce(r.infohash,''), coalesce(r.ed2k_hash,''), coalesce(r.torrent_sha1,''),
			coalesce(r.name,''), coalesce(r.size_bytes,0), coalesce(r.quality_json,'[]'::jsonb)::text,
			coalesce(r.subtitle_json,'[]'::jsonb)::text, coalesce(r.published_at,''),
			coalesce(r.metadata_json,'{}'::jsonb)::text, r.created_at,
			coalesce(p.body_text,'')
		FROM resources r
		LEFT JOIN content_posts p ON p.id = r.post_id
		WHERE r.id IN (
			SELECT owned.id FROM resources owned WHERE owned.post_id = $1
			UNION
			SELECT linked.resource_id FROM resource_posts linked WHERE linked.post_id = $1
		)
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
	return s.CollectionStatsForSources(ctx, []string{sourceID})
}

func (s *Store) CollectionStatsForSources(ctx context.Context, sourceIDs []string) (domain.CollectionStats, error) {
	var stats domain.CollectionStats
	filter, args := collectionSourceFilter(sourceIDs)
	if filter == "" {
		return stats, nil
	}
	// Split the old monster query (a JSONB scan plus a UNION temp table that
	// spilled at work_mem=2MB and joined resources twice) into lean reads that
	// each hit a purpose-built index. Every query keeps the exact same
	// semantics as the aggregate it replaces.
	if err := s.db.QueryRowContext(ctx, `
		SELECT count(*) FROM content_posts p
		WHERE p.source_id IN (`+filter+`)`, args...).Scan(&stats.Posts); err != nil {
		return stats, err
	}
	if err := s.db.QueryRowContext(ctx, `
		SELECT count(*) FROM content_posts p
		WHERE p.source_id IN (`+filter+`) AND `+collectionPostHasImages(), args...).Scan(&stats.ImagePosts); err != nil {
		return stats, err
	}
	// O(1) single index-leaf lookup on (source_id, fetched_at DESC, id).
	var lastCaptured sql.NullTime
	err := s.db.QueryRowContext(ctx, `
		SELECT p.fetched_at FROM content_posts p
		WHERE p.source_id IN (`+filter+`)
		ORDER BY p.fetched_at DESC, p.id
		LIMIT 1`, args...).Scan(&lastCaptured)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return stats, err
	}
	if lastCaptured.Valid {
		value := lastCaptured.Time
		stats.LastCapturedAt = &value
	}
	// A single streaming scan over resources with PK semi-joins replaces the
	// UNION + double join. Orphaned retained rows (post_id IS NULL and no
	// resource_posts link) stay excluded, matching the old query.
	if err := s.db.QueryRowContext(ctx, `
		SELECT count(*), count(DISTINCT r.movie_id)
		FROM resources r
		WHERE (
			r.post_id IS NOT NULL AND EXISTS (
				SELECT 1 FROM content_posts p
				WHERE p.id = r.post_id AND p.source_id IN (`+filter+`)
			)
		) OR EXISTS (
			SELECT 1 FROM resource_posts link
			JOIN content_posts p ON p.id = link.post_id
			WHERE link.resource_id = r.id AND p.source_id IN (`+filter+`)
		)`, args...).Scan(&stats.Resources, &stats.Movies); err != nil {
		return stats, err
	}
	return stats, nil
}

// LoadCollectionSummaryCache reads a persisted summary snapshot. A missing row
// or a database that predates the cache table both report ok=false, err=nil so
// callers simply fall back to recomputing.
func (s *Store) LoadCollectionSummaryCache(ctx context.Context, key string) ([]byte, time.Time, bool, error) {
	var payload []byte
	var updatedAt time.Time
	err := s.db.QueryRowContext(ctx, `
		SELECT payload_json, updated_at FROM collection_summary_cache WHERE cache_key = $1`,
		key).Scan(&payload, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, false, nil
	}
	if err != nil {
		if IsMissingRelation(err) {
			return nil, time.Time{}, false, nil
		}
		return nil, time.Time{}, false, err
	}
	return payload, updatedAt, true, nil
}

// SaveCollectionSummaryCache upserts a summary snapshot. A missing cache table
// is tolerated: persistence is an optimisation, never a requirement.
func (s *Store) SaveCollectionSummaryCache(ctx context.Context, key string, payload []byte) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO collection_summary_cache(cache_key, payload_json, updated_at)
		VALUES($1, $2::jsonb, now())
		ON CONFLICT (cache_key) DO UPDATE
		SET payload_json = excluded.payload_json, updated_at = excluded.updated_at`,
		key, string(payload))
	if err != nil && IsMissingRelation(err) {
		return nil
	}
	return err
}

func (s *Store) FindCollectionImage(ctx context.Context, sourceIDs []string, imageURL string) (CollectionImageOwner, bool, error) {
	imageURL = strings.TrimSpace(imageURL)
	filter, args := collectionSourceFilter(sourceIDs)
	if filter == "" || imageURL == "" {
		return CollectionImageOwner{}, false, nil
	}
	encoded, err := json.Marshal([]string{imageURL})
	if err != nil {
		return CollectionImageOwner{}, false, err
	}
	args = append(args, string(encoded))
	var owner CollectionImageOwner
	err = s.db.QueryRowContext(ctx, `
		SELECT source_id, coalesce(url, '')
		FROM content_posts
		WHERE source_id IN (`+filter+`)
			AND metadata_json->'images' @> $`+strconv.Itoa(len(args))+`::jsonb
		ORDER BY fetched_at DESC, id
		LIMIT 1`, args...).Scan(&owner.SourceID, &owner.PostURL)
	if err == sql.ErrNoRows {
		return CollectionImageOwner{}, false, nil
	}
	if err != nil {
		return CollectionImageOwner{}, false, err
	}
	return owner, true, nil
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

func collectionSourceFilter(sourceIDs []string) (string, []any) {
	seen := make(map[string]bool, len(sourceIDs))
	args := make([]any, 0, len(sourceIDs))
	placeholders := make([]string, 0, len(sourceIDs))
	for _, sourceID := range sourceIDs {
		sourceID = strings.TrimSpace(sourceID)
		if sourceID == "" || seen[sourceID] {
			continue
		}
		seen[sourceID] = true
		args = append(args, sourceID)
		placeholders = append(placeholders, "$"+strconv.Itoa(len(args)))
	}
	return strings.Join(placeholders, ","), args
}

func collectionResourceExists(extra string) string {
	return `(
		EXISTS (
			SELECT 1 FROM resources r
			WHERE r.post_id = p.id` + extra + `
		) OR EXISTS (
			SELECT 1 FROM resource_posts rp
			JOIN resources r ON r.id = rp.resource_id
			WHERE rp.post_id = p.id` + extra + `
		)
	)`
}

func collectionPostHasImages() string {
	return `(CASE WHEN jsonb_typeof(p.metadata_json->'images') = 'array'
		THEN jsonb_array_length(p.metadata_json->'images') > 0 ELSE false END)`
}

func collectionMovieExists() string {
	return `(
		EXISTS (
			SELECT 1 FROM resources r
			WHERE r.post_id = p.id AND r.movie_id IS NOT NULL
		) OR EXISTS (
			SELECT 1 FROM resource_posts rp
			JOIN resources r ON r.id = rp.resource_id
			WHERE rp.post_id = p.id AND r.movie_id IS NOT NULL
		)
	)`
}

func collectionDefaultSort(sort string) bool {
	switch strings.TrimSpace(strings.ToLower(sort)) {
	case "", "recent", "fetched":
		return true
	default:
		return false
	}
}

func collectionPostOrder(sort string) string {
	switch strings.TrimSpace(sort) {
	case "published":
		return "nullif(btrim(p.published_at),'') DESC NULLS LAST, p.id"
	case "resources":
		return `(
			(SELECT count(*) FROM resources r WHERE r.post_id = p.id) +
			(SELECT count(*) FROM resource_posts rp
				JOIN resources r ON r.id = rp.resource_id
				WHERE rp.post_id = p.id AND r.post_id IS DISTINCT FROM p.id)
		) DESC, p.fetched_at DESC, p.id`
	case "images":
		return `CASE WHEN jsonb_typeof(p.metadata_json->'images') = 'array'
			THEN jsonb_array_length(p.metadata_json->'images') ELSE 0 END DESC,
			p.fetched_at DESC, p.id`
	case "title":
		return "lower(p.title), p.id"
	default:
		return "p.fetched_at DESC, p.id"
	}
}

func escapeLike(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `%`, `\%`)
	return strings.ReplaceAll(value, `_`, `\_`)
}
