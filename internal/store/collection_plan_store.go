package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"mgb-light/internal/domain"
)

const collectionPlanColumns = `
	id, name, enabled, source_id, forum_id, type_id, start_page, end_page,
	interval_minutes, schedule_type, cron_expression, cron_timezone,
	include_keywords_json::text, exclude_keywords_json::text,
	last_status, last_error, last_posts, last_resources, last_run_at,
	next_run_at, created_at, updated_at`

func (s *Store) SaveCollectionPlan(ctx context.Context, plan *domain.CollectionPlan) error {
	if plan == nil {
		return errors.New("collection plan is required")
	}
	include, _ := json.Marshal(nonNilStrings(plan.IncludeKeywords))
	exclude, _ := json.Marshal(nonNilStrings(plan.ExcludeKeywords))
	t := now()
	if plan.CreatedAt.IsZero() {
		plan.CreatedAt = t
	}
	plan.UpdatedAt = t
	if plan.NextRunAt.IsZero() {
		plan.NextRunAt = t
	}
	if plan.LastStatus == "" {
		plan.LastStatus = "pending"
	}
	if plan.ScheduleType == "" {
		plan.ScheduleType = "interval"
	}
	if plan.ScheduleType == "cron" && plan.CronTimezone == "" {
		plan.CronTimezone = "Asia/Shanghai"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO collection_plans(id, name, enabled, source_id, forum_id, type_id,
			start_page, end_page, interval_minutes, schedule_type, cron_expression,
			cron_timezone, include_keywords_json, exclude_keywords_json,
			last_status, last_error, last_posts, last_resources, last_run_at,
			next_run_at, created_at, updated_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13::jsonb,$14::jsonb,$15,$16,$17,$18,$19,$20,$21,$22)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, enabled=excluded.enabled,
			source_id=excluded.source_id, forum_id=excluded.forum_id, type_id=excluded.type_id,
			start_page=excluded.start_page, end_page=excluded.end_page,
			interval_minutes=excluded.interval_minutes, schedule_type=excluded.schedule_type,
			cron_expression=excluded.cron_expression, cron_timezone=excluded.cron_timezone,
			include_keywords_json=excluded.include_keywords_json,
			exclude_keywords_json=excluded.exclude_keywords_json,
			last_status=excluded.last_status, last_error=excluded.last_error,
			last_posts=excluded.last_posts, last_resources=excluded.last_resources,
			last_run_at=excluded.last_run_at, next_run_at=excluded.next_run_at,
			updated_at=excluded.updated_at
	`, plan.ID, plan.Name, plan.Enabled, plan.SourceID, plan.ForumID, plan.TypeID,
		plan.StartPage, plan.EndPage, plan.IntervalMinutes, plan.ScheduleType,
		plan.CronExpression, plan.CronTimezone, string(include), string(exclude),
		plan.LastStatus, plan.LastError, plan.LastPosts, plan.LastResources, plan.LastRunAt,
		plan.NextRunAt.UTC(), plan.CreatedAt.UTC(), plan.UpdatedAt.UTC())
	return mapError(err)
}

func (s *Store) ListCollectionPlans(ctx context.Context) ([]domain.CollectionPlan, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+collectionPlanColumns+`
		FROM collection_plans
		ORDER BY enabled DESC, next_run_at, name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.CollectionPlan{}
	for rows.Next() {
		plan, err := scanCollectionPlan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *plan)
	}
	return out, rows.Err()
}

func (s *Store) CollectionPlanByID(ctx context.Context, id string) (*domain.CollectionPlan, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT `+collectionPlanColumns+`
		FROM collection_plans WHERE id = $1`, id)
	return scanCollectionPlan(row)
}

func scanCollectionPlan(row rowScanner) (*domain.CollectionPlan, error) {
	var plan domain.CollectionPlan
	var include, exclude string
	var lastRun sql.NullTime
	if err := row.Scan(
		&plan.ID, &plan.Name, &plan.Enabled, &plan.SourceID, &plan.ForumID, &plan.TypeID,
		&plan.StartPage, &plan.EndPage, &plan.IntervalMinutes, &plan.ScheduleType,
		&plan.CronExpression, &plan.CronTimezone, &include, &exclude,
		&plan.LastStatus, &plan.LastError, &plan.LastPosts, &plan.LastResources,
		&lastRun, &plan.NextRunAt, &plan.CreatedAt, &plan.UpdatedAt,
	); err != nil {
		return nil, mapError(err)
	}
	_ = json.Unmarshal([]byte(include), &plan.IncludeKeywords)
	_ = json.Unmarshal([]byte(exclude), &plan.ExcludeKeywords)
	if lastRun.Valid {
		value := lastRun.Time
		plan.LastRunAt = &value
	}
	return &plan, nil
}

func (s *Store) DeleteCollectionPlan(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM collection_plans WHERE id = $1`, id)
	if err != nil {
		return mapError(err)
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) MarkCollectionPlanRunning(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE collection_plans
		SET last_status='running', last_error='', updated_at=$2
		WHERE id=$1`, id, now())
	return mapError(err)
}

// RecordCollectionPlanResult only touches run metadata. The plan may have been
// paused or edited while a capture was in flight, and saving a full stale
// snapshot would overwrite those changes.
func (s *Store) RecordCollectionPlanResult(ctx context.Context, id, status, errorText string,
	posts, resources int, finishedAt, nextRunAt time.Time,
) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE collection_plans
		SET last_status=$2, last_error=$3, last_posts=$4, last_resources=$5,
			last_run_at=$6::timestamptz, next_run_at=$7::timestamptz, updated_at=$8
		WHERE id=$1`, id, status, errorText, posts, resources,
		finishedAt.UTC(), nextRunAt.UTC(), now())
	return mapError(err)
}

func (s *Store) DueCollectionPlans(ctx context.Context, at time.Time, limit int) ([]domain.CollectionPlan, error) {
	if limit <= 0 || limit > 20 {
		limit = 5
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+collectionPlanColumns+`
		FROM collection_plans
		WHERE enabled = TRUE AND next_run_at <= $1
		ORDER BY next_run_at, id LIMIT $2`, at.UTC(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.CollectionPlan{}
	for rows.Next() {
		plan, err := scanCollectionPlan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *plan)
	}
	return out, rows.Err()
}

func (s *Store) CreateCollectionPlanRun(ctx context.Context, run *domain.CollectionPlanRun) error {
	if run == nil || strings.TrimSpace(run.PlanID) == "" {
		return errors.New("collection plan run requires plan id")
	}
	if run.ID == "" {
		run.ID = stableID("collectionrun", run.PlanID, time.Now().UTC().Format(time.RFC3339Nano))
	}
	if run.Status == "" {
		run.Status = "running"
	}
	if run.StartedAt.IsZero() {
		run.StartedAt = now()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO collection_plan_runs(id, plan_id, status, forum_id, type_id,
			start_page, end_page, posts, resources, skipped, error_text,
			started_at, finished_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
	`, run.ID, run.PlanID, run.Status, run.ForumID, run.TypeID, run.StartPage,
		run.EndPage, run.Posts, run.Resources, run.Skipped, run.Error,
		run.StartedAt.UTC(), run.FinishedAt)
	return mapError(err)
}

func (s *Store) FinishCollectionPlanRun(ctx context.Context, run *domain.CollectionPlanRun) error {
	if run == nil || run.ID == "" {
		return errors.New("collection plan run is required")
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE collection_plan_runs
		SET status=$2, posts=$3, resources=$4, skipped=$5, error_text=$6,
			finished_at=$7
		WHERE id=$1
	`, run.ID, run.Status, run.Posts, run.Resources, run.Skipped, run.Error,
		run.FinishedAt)
	return mapError(err)
}

func (s *Store) CollectionPlanRuns(ctx context.Context, planID string, limit int) ([]domain.CollectionPlanRun, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	query := `
		SELECT id, plan_id, status, forum_id, type_id, start_page, end_page,
			posts, resources, skipped, coalesce(error_text,''), started_at, finished_at
		FROM collection_plan_runs`
	args := []any{limit}
	if strings.TrimSpace(planID) != "" {
		query += ` WHERE plan_id = $2`
		args = append(args, planID)
	}
	query += ` ORDER BY started_at DESC LIMIT $1`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.CollectionPlanRun{}
	for rows.Next() {
		var run domain.CollectionPlanRun
		var finished sql.NullTime
		if err := rows.Scan(&run.ID, &run.PlanID, &run.Status, &run.ForumID,
			&run.TypeID, &run.StartPage, &run.EndPage, &run.Posts, &run.Resources,
			&run.Skipped, &run.Error, &run.StartedAt, &finished); err != nil {
			return nil, err
		}
		if finished.Valid {
			value := finished.Time
			run.FinishedAt = &value
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}
