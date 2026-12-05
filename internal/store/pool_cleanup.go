package store

import (
	"context"
	"errors"
	"strconv"
)

type PoolCleanupResult struct {
	PostsDeleted      int64 `json:"posts_deleted"`
	ResourcesDeleted  int64 `json:"resources_deleted"`
	ResourcesRetained int64 `json:"resources_retained"`
	LinksDeleted      int64 `json:"links_deleted"`
}

func (s *Store) CleanResourcePool(ctx context.Context, sourceIDs []string, jobID string) (PoolCleanupResult, error) {
	var result PoolCleanupResult
	filter, args := collectionSourceFilter(sourceIDs)
	if filter == "" {
		return result, errors.New("resource pool sources are required")
	}
	where := "source_id IN (" + filter + ")"
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `LOCK TABLE content_posts, resources, resource_posts IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return result, err
	}
	postWhere := where
	resourceWhere := where
	if jobID != "" {
		args = append(args, jobID)
		jobParam := "$" + strconv.Itoa(len(args))
		resourceWhere += " AND import_job_id = " + jobParam
		postWhere = resourceWhere + ` AND NOT EXISTS (SELECT 1 FROM resource_posts link
			WHERE link.post_id = content_posts.id AND link.import_job_id IS DISTINCT FROM ` + jobParam + `)`
		if _, err := tx.ExecContext(ctx, `
			UPDATE resources r SET post_id = NULL
			FROM resource_posts link JOIN content_posts p ON p.id = link.post_id
			WHERE r.id = link.resource_id AND r.post_id = link.post_id
				AND link.import_job_id = `+jobParam+` AND p.source_id IN (`+filter+`)`, args...); err != nil {
			return result, err
		}
		deleted, err := tx.ExecContext(ctx, `
			DELETE FROM resource_posts link USING content_posts p
			WHERE p.id = link.post_id AND link.import_job_id = `+jobParam+`
				AND p.source_id IN (`+filter+`)`, args...)
		if err != nil {
			return result, err
		}
		result.LinksDeleted, err = deleted.RowsAffected()
		if err != nil {
			return result, err
		}
	}
	deleted, err := tx.ExecContext(ctx, `DELETE FROM content_posts WHERE `+postWhere, args...)
	if err != nil {
		return result, err
	}
	result.PostsDeleted, err = deleted.RowsAffected()
	if err != nil {
		return result, err
	}
	deleted, err = tx.ExecContext(ctx, `DELETE FROM resources r WHERE `+resourceWhere+`
		AND r.post_id IS NULL
		AND NOT EXISTS (SELECT 1 FROM resource_posts link WHERE link.resource_id = r.id)
		AND NOT EXISTS (SELECT 1 FROM delivery_jobs job WHERE job.resource_id = r.id)`, args...)
	if err != nil {
		return result, err
	}
	result.ResourcesDeleted, err = deleted.RowsAffected()
	if err != nil {
		return result, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM resources WHERE `+resourceWhere, args...).Scan(&result.ResourcesRetained); err != nil {
		return result, err
	}
	if err := tx.Commit(); err != nil {
		return PoolCleanupResult{}, err
	}
	s.bumpCollectionVersion()
	return result, nil
}
