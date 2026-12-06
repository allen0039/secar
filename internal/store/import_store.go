package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"mgb-light/internal/domain"
)

// CreateImportJob records a run before any row is parsed, so an interrupted
// import is visible to the operator instead of disappearing with the process.
func (s *Store) CreateImportJob(ctx context.Context, job *domain.ImportJob) error {
	if job == nil || strings.TrimSpace(job.ID) == "" {
		return errors.New("import job id is required")
	}
	if job.StartedAt.IsZero() {
		job.StartedAt = now()
	}
	if strings.TrimSpace(job.Status) == "" {
		job.Status = "running"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO import_jobs(
			id, kind, file_name, status, rows_analyzed, rows_total, posts_created, posts_updated,
			movies_created, movies_updated, resources_created, resources_skipped,
			size_bytes_total, skipped_json, degraded_json, error, started_at, finished_at, tracks_pool_data
		) VALUES($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13,
			$14::jsonb, $15::jsonb, $16, $17, $18, $19)
	`, job.ID, job.Kind, job.FileName, job.Status, job.Stats.RowsAnalyzed, job.Stats.RowsTotal,
		job.Stats.PostsCreated, job.Stats.PostsUpdated, job.Stats.MoviesCreated,
		job.Stats.MoviesUpdated, job.Stats.ResourcesCreated, job.Stats.ResourcesSkipped,
		job.Stats.SizeBytesTotal, jsonMap(job.Stats.Skipped), jsonMap(job.Stats.Degraded),
		nullable(job.Error), job.StartedAt.UTC(), job.FinishedAt, job.TracksPoolData)
	return mapError(err)
}

// UpdateImportJob persists the latest counters. Import progress is written in
// batches rather than after every row.
func (s *Store) UpdateImportJob(ctx context.Context, job *domain.ImportJob) error {
	if job == nil || strings.TrimSpace(job.ID) == "" {
		return errors.New("import job id is required")
	}
	var finished any
	if job.FinishedAt != nil {
		value := job.FinishedAt.UTC()
		finished = value
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE import_jobs SET status=$2, rows_analyzed=$3, rows_total=$4, posts_created=$5,
			posts_updated=$6, movies_created=$7, movies_updated=$8,
			resources_created=$9, resources_skipped=$10, size_bytes_total=$11,
			skipped_json=$12::jsonb, degraded_json=$13::jsonb, error=$14,
			finished_at=$15
		WHERE id=$1
	`, job.ID, job.Status, job.Stats.RowsAnalyzed, job.Stats.RowsTotal, job.Stats.PostsCreated,
		job.Stats.PostsUpdated, job.Stats.MoviesCreated, job.Stats.MoviesUpdated,
		job.Stats.ResourcesCreated, job.Stats.ResourcesSkipped, job.Stats.SizeBytesTotal,
		jsonMap(job.Stats.Skipped), jsonMap(job.Stats.Degraded), nullable(job.Error), finished)
	if err != nil {
		return mapError(err)
	}
	affected, err := result.RowsAffected()
	if err == nil && affected == 0 {
		return ErrNotFound
	}
	return err
}

func (s *Store) GetImportJob(ctx context.Context, id string) (*domain.ImportJob, error) {
	var job domain.ImportJob
	var skippedJSON, degradedJSON string
	var errorText sql.NullString
	var finished sql.NullTime
	err := s.db.QueryRowContext(ctx, `
		SELECT id, kind, file_name, status, rows_analyzed, rows_total, posts_created, posts_updated,
			movies_created, movies_updated, resources_created, resources_skipped,
			size_bytes_total, skipped_json::text, degraded_json::text, error,
			started_at, finished_at, tracks_pool_data
		FROM import_jobs WHERE id = $1`, id,
	).Scan(&job.ID, &job.Kind, &job.FileName, &job.Status, &job.Stats.RowsAnalyzed, &job.Stats.RowsTotal,
		&job.Stats.PostsCreated, &job.Stats.PostsUpdated, &job.Stats.MoviesCreated,
		&job.Stats.MoviesUpdated, &job.Stats.ResourcesCreated, &job.Stats.ResourcesSkipped,
		&job.Stats.SizeBytesTotal, &skippedJSON, &degradedJSON, &errorText,
		&job.StartedAt, &finished, &job.TracksPoolData)
	if err != nil {
		return nil, mapError(err)
	}
	job.Error = errorText.String
	if finished.Valid {
		value := finished.Time
		job.FinishedAt = &value
	}
	_ = json.Unmarshal([]byte(skippedJSON), &job.Stats.Skipped)
	_ = json.Unmarshal([]byte(degradedJSON), &job.Stats.Degraded)
	// Row-number diagnostics reuse import_items instead of a new column. The
	// count remains exact in skipped_json; this only reloads the bounded sample
	// so import history can show which records were rejected. Jobs without the
	// anomaly never run the extra query.
	if job.Stats.Skipped["no_usable_links"] > 0 {
		rows, queryErr := s.db.QueryContext(ctx, `
			SELECT row_number FROM import_items
			WHERE job_id = $1 AND reason = 'no_usable_links'
			ORDER BY row_number LIMIT $2`, id, domain.MaxImportAnomalySamples)
		if queryErr == nil {
			defer rows.Close()
			for rows.Next() {
				var rowNumber int
				if scanErr := rows.Scan(&rowNumber); scanErr == nil {
					job.Stats.AnomalyRows = append(job.Stats.AnomalyRows, rowNumber)
				}
			}
		}
	}
	return &job, nil
}

func (s *Store) ListImportJobs(ctx context.Context, limit int) ([]domain.ImportJob, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id FROM import_jobs ORDER BY started_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Release the cursor before loading per-job details, which issue their own
	// queries. Holding both would deadlock a single-connection pool.
	if err := rows.Close(); err != nil {
		return nil, err
	}
	out := make([]domain.ImportJob, 0, len(ids))
	for _, id := range ids {
		job, err := s.GetImportJob(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, *job)
	}
	return out, nil
}

func (s *Store) AppendImportItems(ctx context.Context, jobID string, items []domain.ImportItem) error {
	if len(items) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	statement, err := tx.PrepareContext(ctx, `
		INSERT INTO import_items(job_id, row_number, outcome, reason, movie_id, resource_id, external_id)
		VALUES($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT(job_id, row_number) DO UPDATE SET outcome=excluded.outcome,
			reason=excluded.reason, movie_id=excluded.movie_id,
			resource_id=excluded.resource_id, external_id=excluded.external_id`)
	if err != nil {
		return err
	}
	defer statement.Close()
	for _, item := range items {
		if _, err := statement.ExecContext(ctx, jobID, item.RowNumber, item.Outcome,
			nullable(item.Reason), nullable(item.MovieID), nullable(item.ResourceID),
			nullable(item.ExternalID)); err != nil {
			return mapError(err)
		}
	}
	return tx.Commit()
}

// ApplyImportRow writes one planned row atomically. It exists next to
// SaveContentBundle because imports also need per-row created/skipped counts,
// which the generic bundle writer intentionally does not expose.
func (s *Store) ApplyImportRow(ctx context.Context, row domain.ImportRow) (domain.ImportRowResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.ImportRowResult{}, err
	}
	defer tx.Rollback()
	result, err := s.applyImportRowTx(ctx, tx, row, "")
	if err != nil {
		return domain.ImportRowResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.ImportRowResult{}, err
	}
	s.bumpCollectionVersion()
	return result, nil
}

func (s *Store) ApplyImportRowsForJob(ctx context.Context, jobID string, rows []domain.ImportRow) ([]domain.ImportRowResult, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	results := make([]domain.ImportRowResult, 0, len(rows))
	for _, row := range rows {
		result, err := s.applyImportRowTx(ctx, tx, row, jobID)
		if err != nil {
			return nil, fmt.Errorf("import row %d: %w", row.RowNumber, err)
		}
		results = append(results, result)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.bumpCollectionVersion()
	return results, nil
}

// insertContentPostIfMissingTx creates an import post only when the same
// source/external id is not already known. A retained post from a record with
// unusable links must never overwrite a complete post, its metadata, or its
// original import-job attribution, so an existing row is only read. It reports
// whether a row was inserted and always leaves post.ID pointing at the stored
// row.
func insertContentPostIfMissingTx(ctx context.Context, tx *sql.Tx, post *domain.ContentPost, jobID string) (bool, error) {
	if post == nil {
		return false, errors.New("content post is required")
	}
	post.SourceID = strings.TrimSpace(post.SourceID)
	post.ExternalID = strings.TrimSpace(post.ExternalID)
	if post.SourceID == "" || post.ExternalID == "" {
		return false, errors.New("content post source and external id are required")
	}
	if post.ID == "" {
		post.ID = stableID("post", post.SourceID, post.ExternalID)
	}
	if post.ContentHash == "" {
		post.ContentHash = domain.HashName(strings.Join([]string{
			strings.TrimSpace(post.Title), strings.TrimSpace(post.BodyText),
		}, "\x00"))
	}
	warnings := post.ParseWarnings
	if warnings == nil {
		warnings = []string{}
	}
	warningsJSON, _ := json.Marshal(warnings)
	metadataJSON := contentPostMetadataJSON(post)
	t := now()
	var insertedID string
	err := tx.QueryRowContext(ctx, `
		INSERT INTO content_posts(id, source_id, external_id, forum_id, title, url, author,
			published_at, body_text, content_hash, parse_warnings_json, metadata_json, fetched_at, import_job_id)
		VALUES($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, $12::jsonb, $13, $14)
		ON CONFLICT(source_id, external_id) DO NOTHING
		RETURNING id
	`, post.ID, post.SourceID, post.ExternalID, nullable(post.ForumID), post.Title,
		post.URL, nullable(post.Author), nullable(post.PublishedAt), nullable(post.BodyText),
		post.ContentHash, string(warningsJSON), metadataJSON, t, nullable(jobID)).Scan(&insertedID)
	if errors.Is(err, sql.ErrNoRows) {
		// The post already exists: keep its id and leave every stored field,
		// including import_job_id, exactly as it was.
		if lookupErr := tx.QueryRowContext(ctx, `
			SELECT id FROM content_posts WHERE source_id=$1 AND external_id=$2
		`, post.SourceID, post.ExternalID).Scan(&post.ID); lookupErr != nil {
			return false, mapError(lookupErr)
		}
		return false, nil
	}
	if err != nil {
		return false, mapError(err)
	}
	post.ID = insertedID
	post.FetchedAt = t
	return true, nil
}

func (s *Store) applyImportRowTx(ctx context.Context, tx *sql.Tx, row domain.ImportRow, jobID string) (domain.ImportRowResult, error) {
	result := domain.ImportRowResult{}
	if strings.TrimSpace(row.Post.SourceID) == "" || strings.TrimSpace(row.Post.ExternalID) == "" {
		return result, errors.New("import post source and external id are required")
	}
	if row.Movie != nil {
		created, err := upsertMovieTx(ctx, tx, row.Movie)
		if err != nil {
			return result, err
		}
		result.MovieID = row.Movie.ID
		result.MovieCreated = created
	}

	var postCreated bool
	var err error
	if row.RetainPostOnly {
		postCreated, err = insertContentPostIfMissingTx(ctx, tx, &row.Post, jobID)
	} else {
		postCreated, err = upsertContentPostTx(ctx, tx, &row.Post, jobID)
	}
	if err != nil {
		return result, err
	}
	result.PostID = row.Post.ID
	result.PostCreated = postCreated

	for index := range row.Resources {
		resource := &row.Resources[index]
		if resource.SourceID == "" {
			resource.SourceID = row.Post.SourceID
		}
		if resource.PostID == "" {
			resource.PostID = row.Post.ID
		}
		if resource.MovieID == "" && row.Movie != nil {
			resource.MovieID = row.Movie.ID
		}
		created, err := s.upsertResourceTx(ctx, tx, resource, jobID)
		if err != nil {
			return result, err
		}
		result.ResourceIDs = append(result.ResourceIDs, resource.ID)
		if created {
			result.ResourcesCreated++
		} else {
			result.ResourcesSkipped++
		}
	}
	result.Skipped = result.ResourcesSkipped
	return result, nil
}

func jsonMap(value map[string]int) string {
	if value == nil {
		value = map[string]int{}
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

func nonNilMetadata(value map[string]any) map[string]any {
	if value == nil {
		return map[string]any{}
	}
	return value
}

// TouchImportJob is used by long-running importers to publish progress without
// rewriting immutable fields.
func (s *Store) TouchImportJob(ctx context.Context, id string, stats domain.ImportStats) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE import_jobs SET rows_analyzed=$2, rows_total=$3, posts_created=$4, posts_updated=$5,
			movies_created=$6, movies_updated=$7, resources_created=$8,
			resources_skipped=$9, size_bytes_total=$10, skipped_json=$11::jsonb,
			degraded_json=$12::jsonb
		WHERE id=$1
	`, id, stats.RowsAnalyzed, stats.RowsTotal, stats.PostsCreated, stats.PostsUpdated, stats.MoviesCreated,
		stats.MoviesUpdated, stats.ResourcesCreated, stats.ResourcesSkipped,
		stats.SizeBytesTotal, jsonMap(stats.Skipped), jsonMap(stats.Degraded))
	return mapError(err)
}
