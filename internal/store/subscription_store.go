package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"mgb-light/internal/subscription"
)

func (s *Store) SaveSubscription(ctx context.Context, item *subscription.Subscription) error {
	if item == nil {
		return errors.New("subscription is required")
	}
	item.Normalize()
	if err := item.Validate(); err != nil {
		return err
	}
	conditions, _ := json.Marshal(item.Conditions)
	cursor, _ := json.Marshal(item.Cursor)
	t := now()
	if item.CreatedAt.IsZero() {
		item.CreatedAt = t
	}
	item.UpdatedAt = t
	if item.NextRunAt.IsZero() {
		item.NextRunAt = t
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO subscriptions(id, name, enabled, kind, source_id, query,
			conditions_json, interval_minutes, initial_mode, max_pages, auto_push,
			notify_telegram, state, cursor_json, last_run_at, next_run_at,
			created_at, updated_at)
		VALUES($1,$2,$3,$4,$5,$6,$7::jsonb,$8,$9,$10,$11,$12,$13,$14::jsonb,$15,$16,$17,$18)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, enabled=excluded.enabled,
			kind=excluded.kind, source_id=excluded.source_id, query=excluded.query,
			conditions_json=excluded.conditions_json, interval_minutes=excluded.interval_minutes,
			initial_mode=excluded.initial_mode, max_pages=excluded.max_pages,
			auto_push=excluded.auto_push, notify_telegram=excluded.notify_telegram,
			state=excluded.state, cursor_json=excluded.cursor_json,
			last_run_at=excluded.last_run_at, next_run_at=excluded.next_run_at,
			updated_at=excluded.updated_at
	`, item.ID, item.Name, item.Enabled, item.Kind, item.SourceID, item.Query,
		string(conditions), item.IntervalMinutes, item.InitialMode, item.MaxPages,
		item.AutoPush, item.Notify, item.State, string(cursor), item.LastRunAt,
		item.NextRunAt.UTC(), item.CreatedAt.UTC(), item.UpdatedAt.UTC())
	return mapError(err)
}

func (s *Store) ListSubscriptions(ctx context.Context) ([]subscription.Subscription, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, enabled, kind, source_id, query, conditions_json::text,
			interval_minutes, initial_mode, max_pages, auto_push, notify_telegram,
			state, cursor_json::text, last_run_at, next_run_at, created_at, updated_at
		FROM subscriptions ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []subscription.Subscription{}
	for rows.Next() {
		item, err := scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

func (s *Store) SubscriptionByID(ctx context.Context, id string) (*subscription.Subscription, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, enabled, kind, source_id, query, conditions_json::text,
			interval_minutes, initial_mode, max_pages, auto_push, notify_telegram,
			state, cursor_json::text, last_run_at, next_run_at, created_at, updated_at
		FROM subscriptions WHERE id = $1`, id)
	return scanSubscription(row)
}

func scanSubscription(row rowScanner) (*subscription.Subscription, error) {
	var item subscription.Subscription
	var conditions, cursor string
	var lastRun sql.NullTime
	if err := row.Scan(&item.ID, &item.Name, &item.Enabled, &item.Kind, &item.SourceID,
		&item.Query, &conditions, &item.IntervalMinutes, &item.InitialMode,
		&item.MaxPages, &item.AutoPush, &item.Notify, &item.State, &cursor,
		&lastRun, &item.NextRunAt, &item.CreatedAt, &item.UpdatedAt); err != nil {
		return nil, mapError(err)
	}
	_ = json.Unmarshal([]byte(conditions), &item.Conditions)
	_ = json.Unmarshal([]byte(cursor), &item.Cursor)
	if lastRun.Valid {
		value := lastRun.Time
		item.LastRunAt = &value
	}
	return &item, nil
}

func (s *Store) DeleteSubscription(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM subscriptions WHERE id = $1`, id)
	if err != nil {
		return mapError(err)
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DueSubscriptions(ctx context.Context, at time.Time, limit int) ([]subscription.Subscription, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, enabled, kind, source_id, query, conditions_json::text,
			interval_minutes, initial_mode, max_pages, auto_push, notify_telegram,
			state, cursor_json::text, last_run_at, next_run_at, created_at, updated_at
		FROM subscriptions
		WHERE enabled = TRUE AND state <> 'paused' AND next_run_at <= $1
		ORDER BY next_run_at, id LIMIT $2`, at.UTC(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []subscription.Subscription{}
	for rows.Next() {
		item, err := scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

func (s *Store) CreateSubscriptionRun(ctx context.Context, run *subscription.Run) error {
	if run == nil || strings.TrimSpace(run.SubscriptionID) == "" {
		return errors.New("subscription run requires subscription id")
	}
	if run.ID == "" {
		run.ID = stableID("subrun", run.SubscriptionID, time.Now().UTC().Format(time.RFC3339Nano))
	}
	if run.StartedAt.IsZero() {
		run.StartedAt = now()
	}
	if run.Status == "" {
		run.Status = "running"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO subscription_runs(id, subscription_id, status, scanned, matched,
			new_items, pushed, error_text, started_at, finished_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
	`, run.ID, run.SubscriptionID, run.Status, run.Scanned, run.Matched,
		run.NewItems, run.Pushed, nullable(run.Error), run.StartedAt.UTC(), run.FinishedAt)
	return mapError(err)
}

func (s *Store) FinishSubscriptionRun(ctx context.Context, run *subscription.Run) error {
	if run == nil || run.ID == "" {
		return errors.New("subscription run is required")
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE subscription_runs SET status=$2, scanned=$3, matched=$4,
			new_items=$5, pushed=$6, error_text=$7, finished_at=$8 WHERE id=$1
	`, run.ID, run.Status, run.Scanned, run.Matched, run.NewItems, run.Pushed,
		nullable(run.Error), run.FinishedAt)
	return mapError(err)
}

func (s *Store) SubscriptionRuns(ctx context.Context, subscriptionID string, limit int) ([]subscription.Run, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	query := `
		SELECT id, subscription_id, status, scanned, matched, new_items, pushed,
			coalesce(error_text,''), started_at, finished_at
		FROM subscription_runs`
	args := []any{limit}
	if strings.TrimSpace(subscriptionID) != "" {
		query += ` WHERE subscription_id = $2`
		args = append(args, subscriptionID)
	}
	query += ` ORDER BY started_at DESC LIMIT $1`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []subscription.Run{}
	for rows.Next() {
		var run subscription.Run
		var finished sql.NullTime
		if err := rows.Scan(&run.ID, &run.SubscriptionID, &run.Status, &run.Scanned,
			&run.Matched, &run.NewItems, &run.Pushed, &run.Error, &run.StartedAt,
			&finished); err != nil {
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

func (s *Store) SubscriptionItemSeen(ctx context.Context, subscriptionID, itemKey string) (bool, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `
		SELECT count(*) FROM subscription_items
		WHERE subscription_id=$1 AND item_key=$2`, subscriptionID, itemKey).Scan(&count)
	return count > 0, err
}

func (s *Store) RecordSubscriptionItem(ctx context.Context, subscriptionID, itemKey, movieID, resourceID, state string, metadata map[string]any) error {
	if strings.TrimSpace(subscriptionID) == "" || strings.TrimSpace(itemKey) == "" {
		return errors.New("subscription item key is required")
	}
	if state == "" {
		state = "seen"
	}
	encoded, _ := json.Marshal(nonNilMetadata(metadata))
	t := now()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO subscription_items(subscription_id, item_key, movie_id, resource_id,
			state, first_seen_at, last_seen_at, metadata_json)
		VALUES($1,$2,$3,$4,$5,$6,$6,$7::jsonb)
		ON CONFLICT(subscription_id, item_key) DO UPDATE SET
			movie_id=coalesce(excluded.movie_id, subscription_items.movie_id),
			resource_id=coalesce(excluded.resource_id, subscription_items.resource_id),
			state=excluded.state, last_seen_at=excluded.last_seen_at,
			metadata_json=subscription_items.metadata_json || excluded.metadata_json
	`, subscriptionID, itemKey, nullable(movieID), nullable(resourceID), state, t, string(encoded))
	return mapError(err)
}
