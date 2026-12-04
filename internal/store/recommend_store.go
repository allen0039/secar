package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"mgb-light/internal/deliveryroute"
	"mgb-light/internal/domain"
	"mgb-light/internal/recommend"
)

// Recommendation inputs are read from data the app already persists:
//
//   - delivery_attempts joined to delivery_jobs for accepted pushes;
//   - watch_events for detail views and searches;
//   - ranking_entries/ranking_snapshots for popularity;
//   - resources (+resource_payloads) for local deliverability.
//
// Every query is bounded and independent of history size. Nothing here fetches
// resource URIs, torrent payloads or any other resource body.
//
// For delivery success only delivery_attempts.status is trusted:
//   - success           – the target accepted this submission (a real push)
//   - skipped_duplicate – the target already held the hash; no new acceptance
//   - failed            – rejected or unreachable
//
// The job state alone says nothing: `submitted` is also reached when the remote
// already had the hash, and `completed` can describe a file this app never
// pushed.

func (s *Store) RecordWatchEvent(ctx context.Context, event *domain.WatchEvent) error {
	if event == nil || event.MovieID == "" {
		return ErrNotFound
	}
	if event.EventType == "" {
		event.EventType = "view"
	}
	if event.Weight <= 0 {
		event.Weight = 1
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = now()
	}
	if event.ID == "" {
		event.ID = stableID("watch", event.MovieID, event.EventType,
			event.CreatedAt.Format(time.RFC3339Nano))
	}
	metadata, _ := json.Marshal(nonNilMetadata(event.Metadata))
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO watch_events(id, movie_id, event_type, source, weight, metadata_json, created_at)
		VALUES($1,$2,$3,$4,$5,$6::jsonb,$7)
		ON CONFLICT(id) DO NOTHING
	`, event.ID, event.MovieID, event.EventType, event.Source, event.Weight,
		string(metadata), event.CreatedAt.UTC())
	return mapError(err)
}

// RecommendationDeliveryHistory returns one signal per movie whose delivery a
// target actually accepted, with the verifiable time of that acceptance.
//
// Success is read from delivery_attempts.status = 'success', which the delivery
// services write only after the target accepted the submission (qBittorrent
// answered "Ok." to torrents/add, CloudDrive2 returned Success=true from
// AddOfflineFiles). State names alone are not trusted: `submitted` is also
// reached when the target already held the hash, and `completed` can be reported
// for a file this app never pushed.
//
// Excluded automatically because they never write a success attempt:
// skipped_duplicate (remote hash already present), pending (queued only),
// preview/dry-run (no delivery job at all) and every failed submission. A job
// that was accepted and later failed keeps its success row, so the signal
// survives when clear evidence exists.
//
// Decay uses the success attempt's finished_at (falling back to started_at).
// delivery_jobs.updated_at is deliberately ignored: it moves on every status
// refresh and would fake a fresh push.
func (s *Store) RecommendationDeliveryHistory(ctx context.Context, days, limit int) ([]recommend.DeliverySignal, error) {
	if days <= 0 || days > 1095 {
		days = 365
	}
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT j.movie_id, max(coalesce(a.finished_at, a.started_at)) AS accepted_at
		FROM delivery_attempts a
		JOIN delivery_jobs j ON j.id = a.job_id
		WHERE a.status = 'success'
			AND coalesce(a.finished_at, a.started_at) >= now() - ($1::int * interval '1 day')
		GROUP BY j.movie_id
		ORDER BY max(coalesce(a.finished_at, a.started_at)) DESC, j.movie_id
		LIMIT $2`, days, limit)
	if err != nil {
		return nil, err
	}
	type accepted struct {
		movieID string
		at      time.Time
	}
	acceptedAt := []accepted{}
	for rows.Next() {
		var entry accepted
		if err := rows.Scan(&entry.movieID, &entry.at); err != nil {
			rows.Close()
			return nil, err
		}
		acceptedAt = append(acceptedAt, entry)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	// Drain before the movie lookup so the pool is never held by two cursors.
	rows.Close()
	ids := make([]string, 0, len(acceptedAt))
	for _, entry := range acceptedAt {
		ids = append(ids, entry.movieID)
	}
	movies, err := s.moviesByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	signals := make([]recommend.DeliverySignal, 0, len(acceptedAt))
	for _, entry := range acceptedAt {
		if movie, ok := movies[entry.movieID]; ok {
			signals = append(signals, recommend.DeliverySignal{Movie: *movie, SuccessAt: entry.at})
		}
	}
	return signals, nil
}

// RecommendationBrowseSignals folds watch_events into one row per movie.
//
// Only browse event types count. Push/delivery/completed events are ignored
// because delivery history comes from the real attempt log, and counting the
// same preference twice would let it dominate.
func (s *Store) RecommendationBrowseSignals(ctx context.Context, days, limit int) ([]recommend.BrowseSignal, error) {
	if days <= 0 || days > 730 {
		days = 180
	}
	if limit <= 0 || limit > 1000 {
		limit = 300
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT movie_id, count(*)::int, max(created_at) AS last_at
		FROM watch_events
		WHERE created_at >= now() - ($1::int * interval '1 day')
			AND lower(btrim(event_type)) IN ('view', 'detail', 'search')
		GROUP BY movie_id
		ORDER BY max(created_at) DESC, movie_id
		LIMIT $2`, days, limit)
	if err != nil {
		return nil, err
	}
	type browseRow struct {
		movieID string
		events  int
		lastAt  time.Time
	}
	browsed := []browseRow{}
	for rows.Next() {
		var entry browseRow
		if err := rows.Scan(&entry.movieID, &entry.events, &entry.lastAt); err != nil {
			rows.Close()
			return nil, err
		}
		browsed = append(browsed, entry)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	ids := make([]string, 0, len(browsed))
	for _, entry := range browsed {
		ids = append(ids, entry.movieID)
	}
	movies, err := s.moviesByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	signals := make([]recommend.BrowseSignal, 0, len(browsed))
	for _, entry := range browsed {
		if movie, ok := movies[entry.movieID]; ok {
			signals = append(signals, recommend.BrowseSignal{
				Movie: *movie, Events: entry.events, LastAt: entry.lastAt,
			})
		}
	}
	return signals, nil
}

// moviesByIDs loads movie rows in one bounded query. Every caller passes the ids
// of an already limited result set.
func (s *Store) moviesByIDs(ctx context.Context, ids []string) (map[string]*domain.Movie, error) {
	out := make(map[string]*domain.Movie, len(ids))
	unique := nonEmpty(ids)
	if len(unique) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, normalized_code, title, description, release_date, duration_minutes,
			rating, rating_count, cover_url, maker, publisher, series, metadata_json::text,
			created_at, updated_at
		FROM movies WHERE id IN (`+placeholders(len(unique))+`)`, anyArgs(unique)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		movie, err := scanMovie(rows)
		if err != nil {
			return nil, err
		}
		out[movie.ID] = movie
	}
	return out, rows.Err()
}

// RecommendationCandidateBudget bounds each candidate query. The totals decide
// how much work one request may do, not how large the library is.
type RecommendationCandidateBudget struct {
	// Affinity: movies matching a delivery-derived attribute, ordered by
	// popularity. Sized generously so a low-ranked match is never cut before
	// it is scored.
	Affinity int
	// Popular: the hottest movies overall, the pre-existing ordering.
	Popular int
	// Deliverable: movies no target has accepted yet that hold a local
	// deliverable resource, newest first (matches movies_updated_at_idx).
	Deliverable int
}

// DefaultRecommendationCandidateBudget is the budget used when delivery history
// exists. Popular matches the pre-existing single-pool limit of 600 rows, so the
// no-history fallback is unchanged; the other two pools are additions.
func DefaultRecommendationCandidateBudget() RecommendationCandidateBudget {
	return RecommendationCandidateBudget{Affinity: 500, Popular: 600, Deliverable: 800}
}

func (b RecommendationCandidateBudget) normalized() RecommendationCandidateBudget {
	if b.Affinity < 0 || b.Affinity > 2000 {
		b.Affinity = 0
	}
	if b.Popular < 0 || b.Popular > 2000 {
		b.Popular = 600
	}
	if b.Deliverable < 0 || b.Deliverable > 2000 {
		b.Deliverable = 0
	}
	return b
}

// RecommendationCandidates gathers the bounded candidate pool.
//
// The pool is a union of three bounded queries rather than one popularity
// ordering, because a single "top N by heat" limit silently drops related or
// deliverable movies before scoring ever sees them:
//
//  1. affinity   – attribute matches from the delivery profile;
//  2. popular    – the hot set, so no-history fallback still works;
//  3. deliverable – unpushed movies with a local deliverable resource, so the
//     primary recommendation list is not limited to hot movies.
//
// Deliverability is computed from the existing movie–resource link and the
// delivery route table in one batched query over the union; no external link is
// probed and no resource body is loaded. The three candidate queries plus the
// deliverability query make at most four round trips, regardless of library
// size.
func (s *Store) RecommendationCandidates(ctx context.Context, keys recommend.AffinityKeys, budget RecommendationCandidateBudget) ([]recommend.Candidate, error) {
	budget = budget.normalized()
	out := []recommend.Candidate{}
	seen := map[string]int{}
	add := func(candidates []recommend.Candidate) {
		for _, candidate := range candidates {
			if index, ok := seen[candidate.Movie.ID]; ok {
				out[index].Deliverable = out[index].Deliverable || candidate.Deliverable
				continue
			}
			seen[candidate.Movie.ID] = len(out)
			out = append(out, candidate)
		}
	}
	if budget.Affinity > 0 && !keys.Empty() {
		candidates, err := s.recommendationAffinityCandidates(ctx, keys, budget.Affinity)
		if err != nil {
			return nil, err
		}
		add(candidates)
	}
	if budget.Popular > 0 {
		candidates, err := s.recommendationPopularCandidates(ctx, budget.Popular)
		if err != nil {
			return nil, err
		}
		add(candidates)
	}
	if budget.Deliverable > 0 {
		ids, err := s.recommendationUnpushedDeliverableMovieIDs(ctx, budget.Deliverable)
		if err != nil {
			return nil, err
		}
		candidates, err := s.recommendationCandidatesByIDs(ctx, ids)
		if err != nil {
			return nil, err
		}
		add(candidates)
	}
	if len(out) > 0 {
		ids := make([]string, 0, len(out))
		for _, candidate := range out {
			ids = append(ids, candidate.Movie.ID)
		}
		deliverable, err := s.deliverableMovieIDs(ctx, ids)
		if err != nil {
			return nil, err
		}
		for index := range out {
			out[index].Deliverable = deliverable[out[index].Movie.ID]
		}
	}
	return out, nil
}

const recommendationMovieColumns = `
	m.id, coalesce(m.normalized_code,''), m.title, coalesce(m.description,''),
	coalesce(m.release_date,''), coalesce(m.duration_minutes,0), coalesce(m.rating,0),
	coalesce(m.rating_count,0), coalesce(m.cover_url,''), coalesce(m.maker,''),
	coalesce(m.publisher,''), coalesce(m.series,''), m.metadata_json::text,
	m.created_at, m.updated_at`

// recommendationRankingColumns returns the popularity score and last-seen time.
// They are columns 16 and 17 of the candidate SELECT list.
const recommendationRankingColumns = `
	coalesce((
		SELECT max(case when rs.captured_at >= now() - interval '60 days'
			then greatest(0, 101 - re.rank)::double precision else 0 end)
		FROM ranking_entries re
		JOIN ranking_snapshots rs ON rs.id = re.snapshot_id
		WHERE re.movie_id = m.id
	), 0),
	(
		SELECT max(rs.captured_at)
		FROM ranking_entries re
		JOIN ranking_snapshots rs ON rs.id = re.snapshot_id
		WHERE re.movie_id = m.id
	)`

func (s *Store) recommendationAffinityCandidates(ctx context.Context, keys recommend.AffinityKeys, limit int) ([]recommend.Candidate, error) {
	predicate, args := affinityPredicate(keys)
	if predicate == "" {
		return nil, nil
	}
	args = append(args, limit)
	// ORDER BY ordinals: 16 = popularity, 7 = rating, 15 = updated_at, 1 = id.
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+recommendationMovieColumns+`, `+recommendationRankingColumns+`, false
		FROM movies m
		WHERE `+predicate+`
		ORDER BY 16 DESC, 7 DESC, 15 DESC, 1
		LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	return scanRecommendationCandidates(rows)
}

func (s *Store) recommendationPopularCandidates(ctx context.Context, limit int) ([]recommend.Candidate, error) {
	// ORDER BY ordinals: 16 = popularity, 7 = rating, 15 = updated_at, 1 = id.
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+recommendationMovieColumns+`, `+recommendationRankingColumns+`, false
		FROM movies m
		ORDER BY 16 DESC, 7 DESC, 15 DESC, 1
		LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return scanRecommendationCandidates(rows)
}

// recommendationUnpushedDeliverableMovieIDs lists movies no target has accepted
// that still hold a local deliverable resource. The ordering matches
// movies_updated_at_idx; the query stops after LIMIT matches.
func (s *Store) recommendationUnpushedDeliverableMovieIDs(ctx context.Context, limit int) ([]string, error) {
	deliverable, args := deliverableResourcePredicate(0)
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, `
		SELECT m.id
		FROM movies m
		WHERE EXISTS (SELECT 1 FROM resources r WHERE r.movie_id = m.id AND (`+deliverable+`))
			AND NOT EXISTS (
				SELECT 1 FROM delivery_jobs j
				JOIN delivery_attempts a ON a.job_id = j.id
				WHERE j.movie_id = m.id AND a.status = 'success'
			)
		ORDER BY m.updated_at DESC, m.id
		LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) recommendationCandidatesByIDs(ctx context.Context, ids []string) ([]recommend.Candidate, error) {
	unique := nonEmpty(ids)
	if len(unique) == 0 {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+recommendationMovieColumns+`, `+recommendationRankingColumns+`, false
		FROM movies m
		WHERE m.id IN (`+placeholders(len(unique))+`)
		ORDER BY 16 DESC, 7 DESC, 15 DESC, 1`, anyArgs(unique)...)
	if err != nil {
		return nil, err
	}
	return scanRecommendationCandidates(rows)
}

// deliverableMovieIDs marks which of the given movies hold a locally
// deliverable resource. One batched query over the already bounded candidate
// pool.
func (s *Store) deliverableMovieIDs(ctx context.Context, ids []string) (map[string]bool, error) {
	unique := nonEmpty(ids)
	out := make(map[string]bool, len(unique))
	if len(unique) == 0 {
		return out, nil
	}
	deliverable, routeArgs := deliverableResourcePredicate(len(unique))
	args := append(anyArgs(unique), routeArgs...)
	rows, err := s.db.QueryContext(ctx, `
		SELECT m.id
		FROM movies m
		WHERE m.id IN (`+placeholders(len(unique))+`)
			AND EXISTS (SELECT 1 FROM resources r WHERE r.movie_id = m.id AND (`+deliverable+`))`,
		args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

func scanRecommendationCandidates(rows *sql.Rows) ([]recommend.Candidate, error) {
	defer rows.Close()
	out := []recommend.Candidate{}
	for rows.Next() {
		var candidate recommend.Candidate
		movie := &candidate.Movie
		var code, description, release, cover, maker, publisher, series, metadata string
		var duration, ratingCount int
		var rating float64
		var lastRanked sql.NullTime
		if err := rows.Scan(&movie.ID, &code, &movie.Title, &description, &release,
			&duration, &rating, &ratingCount, &cover, &maker, &publisher, &series,
			&metadata, &movie.CreatedAt, &movie.UpdatedAt, &candidate.RankingScore,
			&lastRanked, &candidate.Deliverable); err != nil {
			return nil, err
		}
		movie.NormalizedCode = code
		movie.Description = description
		movie.ReleaseDate = release
		movie.DurationMinutes = duration
		movie.Rating = rating
		movie.RatingCount = ratingCount
		movie.CoverURL = cover
		movie.Maker = maker
		movie.Publisher = publisher
		movie.Series = series
		decodeMovieMetadata(metadata, movie)
		if lastRanked.Valid {
			candidate.LastRankedAt = lastRanked.Time
		}
		out = append(out, candidate)
	}
	return out, rows.Err()
}

// deliverableResourcePredicate builds the SQL condition for "this resource can
// be handed to a delivery target".
//
// It reuses the routing table plus the same asset-completeness rules the
// delivery services enforce before they touch a target: a magnet needs an
// infohash, an ED2K asset needs a 32 hex character hash, and a torrent file
// needs a stored payload. External links and any (source, asset) pair the route
// table does not support are never deliverable.
//
// start is the number of placeholders the caller already used; the returned
// args must be appended after the caller's own args.
func deliverableResourcePredicate(start int) (string, []any) {
	routes := deliveryroute.Routes()
	clauses := make([]string, 0, len(routes))
	args := make([]any, 0, len(routes)*2)
	for _, route := range routes {
		var clause string
		switch route.AssetType {
		case "magnet":
			clause = "btrim(coalesce(r.infohash,'')) <> ''"
		case "torrent_file":
			clause = "EXISTS (SELECT 1 FROM resource_payloads rp WHERE rp.resource_id = r.id)"
		case "ed2k":
			clause = "length(btrim(coalesce(r.ed2k_hash,''))) = 32"
		default:
			continue
		}
		args = append(args, route.SourceID, route.AssetType)
		clauses = append(clauses, "(r.source_id = $"+strconv.Itoa(start+len(args)-1)+
			" AND r.asset_type = $"+strconv.Itoa(start+len(args))+" AND "+clause+")")
	}
	if len(clauses) == 0 {
		return "false", args
	}
	return strings.Join(clauses, " OR "), args
}

// affinityPredicate builds the attribute match for delivery-derived keys.
//
// Series and maker are plain column equality on `movies.series` / `movies.maker`
// (the keys come from those same columns, so no normalisation drift is possible)
// and are served by the btree indexes from migration 018. Performers and tags use
// jsonb containment (`@>`) served by that migration's metadata GIN index. Every
// value is a bound parameter and the key lists are bounded by
// recommend.Profile.DeliveryKeys, so the predicate stays a bounded index lookup
// rather than a per-movie scan.
func affinityPredicate(keys recommend.AffinityKeys) (string, []any) {
	clauses := []string{}
	args := []any{}
	inList := func(column string, values []string) {
		values = nonEmpty(values)
		if len(values) == 0 {
			return
		}
		clauses = append(clauses, column+" IN ("+appendArgs(&args, values)+")")
	}
	inList("m.series", keys.Series)
	inList("m.maker", keys.Makers)
	if performers := nonEmpty(keys.Actors); len(performers) > 0 {
		for _, performer := range performers {
			encoded, err := json.Marshal(map[string]any{
				"performers": []map[string]any{{"name": performer}},
			})
			if err != nil {
				continue
			}
			clauses = append(clauses, "m.metadata_json @> $"+appendArg(&args, string(encoded))+"::jsonb")
		}
	}
	if tags := nonEmpty(keys.Tags); len(tags) > 0 {
		for _, tag := range tags {
			encoded, err := json.Marshal(map[string]any{"tags": []string{tag}})
			if err != nil {
				continue
			}
			clauses = append(clauses, "m.metadata_json @> $"+appendArg(&args, string(encoded))+"::jsonb")
		}
	}
	if len(clauses) == 0 {
		return "", args
	}
	return "(" + strings.Join(clauses, " OR ") + ")", args
}

func placeholders(count int) string {
	values := make([]string, 0, count)
	for index := 1; index <= count; index++ {
		values = append(values, "$"+strconv.Itoa(index))
	}
	return strings.Join(values, ",")
}

// appendArg appends one value and returns its placeholder number.
func appendArg(args *[]any, value any) string {
	*args = append(*args, value)
	return strconv.Itoa(len(*args))
}

// appendArgs appends string values to args and returns the matching placeholder
// list. The placeholder numbers continue from the current args length.
func appendArgs(args *[]any, values []string) string {
	start := len(*args)
	parts := make([]string, 0, len(values))
	for index, value := range values {
		*args = append(*args, value)
		parts = append(parts, "$"+strconv.Itoa(start+index+1))
	}
	return strings.Join(parts, ",")
}

func anyArgs(values []string) []any {
	out := make([]any, 0, len(values))
	for _, value := range values {
		out = append(out, value)
	}
	return out
}

// nonEmpty trims values, drops empties, and removes duplicates while keeping
// the first-seen order.
func nonEmpty(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	return out
}

func decodeMovieMetadata(raw string, movie *domain.Movie) {
	if raw == "" {
		return
	}
	var values map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &values) != nil {
		return
	}
	_ = json.Unmarshal(values["directors"], &movie.Directors)
	_ = json.Unmarshal(values["performers"], &movie.Performers)
	_ = json.Unmarshal(values["tags"], &movie.Tags)
	_ = json.Unmarshal(values["parse_warnings"], &movie.ParseWarnings)
	movie.Metadata = make(map[string]any, len(values))
	for key, value := range values {
		var decoded any
		if json.Unmarshal(value, &decoded) == nil {
			movie.Metadata[key] = decoded
		}
	}
}
