package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"mgb-light/internal/domain"
	"mgb-light/internal/quality"
	"mgb-light/internal/subscription"
)

const subscriptionColumns = `id, name, enabled, kind, source_id, query, conditions_json::text,
	interval_minutes, initial_mode, max_pages, auto_push, notify_telegram,
	state, cursor_json::text, last_run_at, next_run_at, created_at, updated_at,
	target_type, target_value, delivery_target, save_path, skip_emby_existing,
	include_keywords_json::text, exclude_keywords_json::text, forums_json::text,
	sources_json::text, min_size_bytes, max_size_bytes, required_tier,
	upgrade_enabled, upgrade_cutoff_tier, upgrade_cleanup_mode, delay_hours`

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
	includeKeywords, _ := json.Marshal(nonNilStrings(item.IncludeKeywords))
	excludeKeywords, _ := json.Marshal(nonNilStrings(item.ExcludeKeywords))
	forums, _ := json.Marshal(nonNilStrings(item.Forums))
	sources, _ := json.Marshal(nonNilStrings(item.Sources))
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
			created_at, updated_at, target_type, target_value, delivery_target,
			save_path, skip_emby_existing, include_keywords_json, exclude_keywords_json,
			forums_json, sources_json, min_size_bytes, max_size_bytes, required_tier,
			upgrade_enabled, upgrade_cutoff_tier, upgrade_cleanup_mode, delay_hours)
		VALUES($1,$2,$3,$4,$5,$6,$7::jsonb,$8,$9,$10,$11,$12,$13,$14::jsonb,$15,$16,$17,$18,
			$19,$20,$21,$22,$23,$24::jsonb,$25::jsonb,$26::jsonb,$27::jsonb,$28,$29,$30,
			$31,$32,$33,$34)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, enabled=excluded.enabled,
			kind=excluded.kind, source_id=excluded.source_id, query=excluded.query,
			conditions_json=excluded.conditions_json, interval_minutes=excluded.interval_minutes,
			initial_mode=excluded.initial_mode, max_pages=excluded.max_pages,
			auto_push=excluded.auto_push, notify_telegram=excluded.notify_telegram,
			state=excluded.state, cursor_json=excluded.cursor_json,
			last_run_at=excluded.last_run_at, next_run_at=excluded.next_run_at,
			updated_at=excluded.updated_at, target_type=excluded.target_type,
			target_value=excluded.target_value, delivery_target=excluded.delivery_target,
			save_path=excluded.save_path, skip_emby_existing=excluded.skip_emby_existing,
			include_keywords_json=excluded.include_keywords_json,
			exclude_keywords_json=excluded.exclude_keywords_json,
			forums_json=excluded.forums_json, sources_json=excluded.sources_json,
			min_size_bytes=excluded.min_size_bytes, max_size_bytes=excluded.max_size_bytes,
			required_tier=excluded.required_tier, upgrade_enabled=excluded.upgrade_enabled,
			upgrade_cutoff_tier=excluded.upgrade_cutoff_tier,
			upgrade_cleanup_mode=excluded.upgrade_cleanup_mode, delay_hours=excluded.delay_hours
	`, item.ID, item.Name, item.Enabled, item.Kind, item.SourceID, item.Query,
		string(conditions), item.IntervalMinutes, item.InitialMode, item.MaxPages,
		item.AutoPush, item.Notify, item.State, string(cursor), item.LastRunAt,
		item.NextRunAt.UTC(), item.CreatedAt.UTC(), item.UpdatedAt.UTC(),
		item.TargetType, item.TargetValue, item.DeliveryTarget, item.SavePath,
		item.SkipEmbyExisting, string(includeKeywords), string(excludeKeywords),
		string(forums), string(sources), item.MinSizeBytes, item.MaxSizeBytes,
		item.RequiredTier, item.UpgradeEnabled, item.UpgradeCutoffTier,
		item.UpgradeCleanupMode, item.DelayHours)
	return mapError(err)
}

// UpdateSubscriptionForm writes only the operator-editable columns of an
// existing subscription. Scheduler-owned fields (state, cursor, last_run_at,
// next_run_at, created_at) are left untouched in the database, so a form save
// and a concurrent scheduler run can be applied in either order without
// overwriting each other. Callers that create a subscription use
// SaveSubscription instead.
func (s *Store) UpdateSubscriptionForm(ctx context.Context, item *subscription.Subscription) error {
	if item == nil {
		return errors.New("subscription is required")
	}
	item.Normalize()
	if err := item.Validate(); err != nil {
		return err
	}
	conditions, _ := json.Marshal(item.Conditions)
	includeKeywords, _ := json.Marshal(nonNilStrings(item.IncludeKeywords))
	excludeKeywords, _ := json.Marshal(nonNilStrings(item.ExcludeKeywords))
	forums, _ := json.Marshal(nonNilStrings(item.Forums))
	sources, _ := json.Marshal(nonNilStrings(item.Sources))
	result, err := s.db.QueryContext(ctx, `
		UPDATE subscriptions SET name=$2, enabled=$3, kind=$4, source_id=$5, query=$6,
			conditions_json=$7::jsonb, interval_minutes=$8, initial_mode=$9, max_pages=$10,
			auto_push=$11, notify_telegram=$12, target_type=$13, target_value=$14,
			delivery_target=$15, save_path=$16, skip_emby_existing=$17,
			include_keywords_json=$18::jsonb, exclude_keywords_json=$19::jsonb,
			forums_json=$20::jsonb, sources_json=$21::jsonb, min_size_bytes=$22,
			max_size_bytes=$23, required_tier=$24, upgrade_enabled=$25,
			upgrade_cutoff_tier=$26, upgrade_cleanup_mode=$27, delay_hours=$28,
			updated_at=$29
		WHERE id=$1
		RETURNING `+subscriptionColumns,
		item.ID, item.Name, item.Enabled, item.Kind, item.SourceID, item.Query,
		string(conditions), item.IntervalMinutes, item.InitialMode, item.MaxPages,
		item.AutoPush, item.Notify, item.TargetType, item.TargetValue,
		item.DeliveryTarget, item.SavePath, item.SkipEmbyExisting,
		string(includeKeywords), string(excludeKeywords), string(forums), string(sources),
		item.MinSizeBytes, item.MaxSizeBytes, item.RequiredTier, item.UpgradeEnabled,
		item.UpgradeCutoffTier, item.UpgradeCleanupMode, item.DelayHours, now())
	if err != nil {
		return mapError(err)
	}
	defer result.Close()
	if !result.Next() {
		if err := result.Err(); err != nil {
			return mapError(err)
		}
		return ErrNotFound
	}
	saved, err := scanSubscription(result)
	if err != nil {
		return err
	}
	// Return the row exactly as stored: scheduler-owned columns (state, cursor,
	// next_run_at, created_at) are not part of the form payload and must not be
	// echoed back as if the operator had just written them.
	*item = *saved
	return nil
}

// UpdateSubscriptionSchedule writes only the scheduler-owned columns. It never
// touches the form fields, so editing a subscription while a run completes
// cannot be undone by the run's stale in-memory copy.
func (s *Store) UpdateSubscriptionSchedule(ctx context.Context, id, state string, cursor map[string]any, lastRunAt, nextRunAt time.Time) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("subscription id is required")
	}
	encoded, _ := json.Marshal(nonNilMetadata(cursor))
	result, err := s.db.ExecContext(ctx, `
		UPDATE subscriptions SET state=$2, cursor_json=$3::jsonb, last_run_at=$4,
			next_run_at=$5, updated_at=$6 WHERE id=$1
	`, id, state, string(encoded), lastRunAt.UTC(), nextRunAt.UTC(), now())
	if err != nil {
		return mapError(err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return mapError(err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateSubscriptionNextRun re-arms only the scheduler cursor after a failed
// run, leaving any concurrent form edit intact.
func (s *Store) UpdateSubscriptionNextRun(ctx context.Context, id string, nextRunAt time.Time) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("subscription id is required")
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE subscriptions SET next_run_at=$2, updated_at=$3 WHERE id=$1`,
		id, nextRunAt.UTC(), now())
	return mapError(err)
}

func (s *Store) ListSubscriptions(ctx context.Context) ([]subscription.Subscription, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions ORDER BY name, id`)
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
	row := s.db.QueryRowContext(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions WHERE id = $1`, id)
	return scanSubscription(row)
}

func scanSubscription(row rowScanner) (*subscription.Subscription, error) {
	var item subscription.Subscription
	var conditions, cursor string
	var includeKeywords, excludeKeywords, forums, sources string
	var lastRun sql.NullTime
	if err := row.Scan(&item.ID, &item.Name, &item.Enabled, &item.Kind, &item.SourceID,
		&item.Query, &conditions, &item.IntervalMinutes, &item.InitialMode,
		&item.MaxPages, &item.AutoPush, &item.Notify, &item.State, &cursor,
		&lastRun, &item.NextRunAt, &item.CreatedAt, &item.UpdatedAt,
		&item.TargetType, &item.TargetValue, &item.DeliveryTarget, &item.SavePath,
		&item.SkipEmbyExisting, &includeKeywords, &excludeKeywords, &forums, &sources,
		&item.MinSizeBytes, &item.MaxSizeBytes, &item.RequiredTier,
		&item.UpgradeEnabled, &item.UpgradeCutoffTier, &item.UpgradeCleanupMode,
		&item.DelayHours); err != nil {
		return nil, mapError(err)
	}
	_ = json.Unmarshal([]byte(conditions), &item.Conditions)
	_ = json.Unmarshal([]byte(cursor), &item.Cursor)
	_ = json.Unmarshal([]byte(includeKeywords), &item.IncludeKeywords)
	_ = json.Unmarshal([]byte(excludeKeywords), &item.ExcludeKeywords)
	_ = json.Unmarshal([]byte(forums), &item.Forums)
	_ = json.Unmarshal([]byte(sources), &item.Sources)
	if item.DeliveryTarget == "" {
		item.DeliveryTarget = subscription.DeliveryAuto
	}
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
	rows, err := s.db.QueryContext(ctx, `SELECT `+subscriptionColumns+`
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

// ActiveEventDrivenSubscriptions returns subscriptions that react to resources
// entering the pool. Legacy discovery kinds are excluded because they are
// driven by the scheduler instead.
func (s *Store) ActiveEventDrivenSubscriptions(ctx context.Context) ([]subscription.Subscription, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+subscriptionColumns+`
		FROM subscriptions
		WHERE enabled = TRUE AND state <> 'paused'
			AND kind IN ('pool_rule','movie','actor','maker','series')
		ORDER BY name, id`)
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

// Deprecated: RecordSubscriptionItem writes only the legacy columns. New code
// uses UpsertSubscriptionItem so the full lifecycle state is persisted.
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
			state, first_seen_at, last_seen_at, metadata_json, updated_at)
		VALUES($1,$2,$3,$4,$5,$6,$6,$7::jsonb,$6)
		ON CONFLICT(subscription_id, item_key) DO UPDATE SET
			movie_id=coalesce(excluded.movie_id, subscription_items.movie_id),
			resource_id=coalesce(excluded.resource_id, subscription_items.resource_id),
			state=excluded.state, last_seen_at=excluded.last_seen_at,
			updated_at=excluded.updated_at,
			metadata_json=subscription_items.metadata_json || excluded.metadata_json
	`, subscriptionID, itemKey, nullable(movieID), nullable(resourceID), state, t, string(encoded))
	return mapError(err)
}

const subscriptionItemColumns = `subscription_id, item_key, coalesce(movie_id,''),
	coalesce(resource_id,''), state, coalesce(code,''), coalesce(delivery_job_id,''),
	current_tier, desired_tier, eligible_at, emby_item_ids_json::text,
	first_seen_at, last_seen_at, updated_at, metadata_json::text`

func (s *Store) UpsertSubscriptionItem(ctx context.Context, item *subscription.Item) error {
	if item == nil || strings.TrimSpace(item.SubscriptionID) == "" || strings.TrimSpace(item.ItemKey) == "" {
		return errors.New("subscription item requires subscription id and key")
	}
	if strings.TrimSpace(item.State) == "" {
		item.State = subscription.ItemWaitingResource
	}
	embyIDs, _ := json.Marshal(nonNilStrings(item.EmbyItemIDs))
	metadata, _ := json.Marshal(nonNilMetadata(item.Metadata))
	t := now()
	if item.FirstSeenAt.IsZero() {
		item.FirstSeenAt = t
	}
	item.LastSeenAt = t
	item.UpdatedAt = t
	var eligible any
	if item.EligibleAt != nil {
		eligible = item.EligibleAt.UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO subscription_items(subscription_id, item_key, movie_id, resource_id,
			state, code, delivery_job_id, current_tier, desired_tier, eligible_at,
			emby_item_ids_json, first_seen_at, last_seen_at, updated_at, metadata_json)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11::jsonb,$12,$13,$14,$15::jsonb)
		ON CONFLICT(subscription_id, item_key) DO UPDATE SET
			movie_id=COALESCE(excluded.movie_id, subscription_items.movie_id),
			resource_id=excluded.resource_id,
			state=excluded.state, code=excluded.code,
			delivery_job_id=excluded.delivery_job_id,
			current_tier=excluded.current_tier, desired_tier=excluded.desired_tier,
			eligible_at=excluded.eligible_at,
			emby_item_ids_json=excluded.emby_item_ids_json,
			last_seen_at=excluded.last_seen_at, updated_at=excluded.updated_at,
			metadata_json=subscription_items.metadata_json || excluded.metadata_json
	`, item.SubscriptionID, item.ItemKey, nullable(item.MovieID), nullable(item.ResourceID),
		item.State, item.Code, nullable(item.DeliveryJobID), item.CurrentTier,
		item.DesiredTier, eligible, string(embyIDs), item.FirstSeenAt.UTC(),
		item.LastSeenAt.UTC(), item.UpdatedAt.UTC(), string(metadata))
	if err != nil {
		return mapError(err)
	}
	return nil
}

func (s *Store) ListSubscriptionItems(ctx context.Context, subscriptionID, state string, limit int) ([]subscription.Item, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	query := `SELECT ` + subscriptionItemColumns + ` FROM subscription_items WHERE subscription_id = $1`
	args := []any{subscriptionID}
	if strings.TrimSpace(state) != "" {
		query += ` AND state = $2`
		args = append(args, strings.TrimSpace(state))
	}
	query += fmt.Sprintf(` ORDER BY last_seen_at DESC, item_key LIMIT $%d`, len(args)+1)
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []subscription.Item{}
	for rows.Next() {
		item, err := scanSubscriptionItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return s.hydrateSubscriptionItems(ctx, out), nil
}

func (s *Store) SubscriptionItemByKey(ctx context.Context, subscriptionID, itemKey string) (*subscription.Item, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+subscriptionItemColumns+`
		FROM subscription_items WHERE subscription_id = $1 AND item_key = $2`,
		subscriptionID, itemKey)
	item, err := scanSubscriptionItem(row)
	if err != nil {
		return nil, err
	}
	hydrated := s.hydrateSubscriptionItems(ctx, []subscription.Item{*item})
	return &hydrated[0], nil
}

func scanSubscriptionItem(row rowScanner) (*subscription.Item, error) {
	var item subscription.Item
	var eligible sql.NullTime
	var embyIDs, metadata string
	if err := row.Scan(&item.SubscriptionID, &item.ItemKey, &item.MovieID,
		&item.ResourceID, &item.State, &item.Code, &item.DeliveryJobID,
		&item.CurrentTier, &item.DesiredTier, &eligible, &embyIDs,
		&item.FirstSeenAt, &item.LastSeenAt, &item.UpdatedAt, &metadata); err != nil {
		return nil, mapError(err)
	}
	if eligible.Valid {
		value := eligible.Time
		item.EligibleAt = &value
	}
	_ = json.Unmarshal([]byte(embyIDs), &item.EmbyItemIDs)
	_ = json.Unmarshal([]byte(metadata), &item.Metadata)
	return &item, nil
}

func (s *Store) hydrateSubscriptionItems(ctx context.Context, items []subscription.Item) []subscription.Item {
	for index := range items {
		item := &items[index]
		item.CurrentTierLabel = quality.TierLabel(quality.Tier(item.CurrentTier))
		item.DesiredTierLabel = quality.TierLabel(quality.Tier(item.DesiredTier))
		if item.MovieID != "" {
			if movie, err := s.MovieByID(ctx, item.MovieID); err == nil {
				item.Movie = movie
				if item.Code == "" {
					item.Code = movie.NormalizedCode
				}
			}
		}
		if item.ResourceID != "" {
			if resource, err := s.ResourceByID(ctx, item.ResourceID); err == nil {
				item.Resource = resource
			}
		}
	}
	return items
}

func (s *Store) SubscriptionItemCounts(ctx context.Context) (map[string]subscription.ItemCounts, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT subscription_id, state, count(*) FROM subscription_items
		GROUP BY subscription_id, state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]subscription.ItemCounts{}
	for rows.Next() {
		var subscriptionID, state string
		var count int
		if err := rows.Scan(&subscriptionID, &state, &count); err != nil {
			return nil, err
		}
		counts := out[subscriptionID]
		counts.Total += count
		switch state {
		case subscription.ItemWaitingResource:
			counts.WaitingResource += count
		case subscription.ItemWaitingDelay:
			counts.WaitingDelay += count
		case subscription.ItemPendingReview:
			counts.PendingReview += count
		case subscription.ItemPushed:
			counts.Pushed += count
		case subscription.ItemUpgrading:
			counts.Upgrading += count
		case subscription.ItemPendingCleanup:
			counts.PendingCleanup += count
		case subscription.ItemCompleted:
			counts.Completed += count
		case subscription.ItemSkippedEmby:
			counts.SkippedEmby += count
		case subscription.ItemUserDeleted:
			counts.UserDeleted += count
		case subscription.ItemIgnored:
			counts.Ignored += count
		}
		out[subscriptionID] = counts
	}
	return out, rows.Err()
}

// WaitingSubscriptionItemsForMovies returns items still waiting for a resource
// for any of the supplied movies or codes.
func (s *Store) WaitingSubscriptionItemsForMovies(ctx context.Context, movieIDs []string, codes []string) ([]subscription.Item, error) {
	movieIDs = uniqueNonEmpty(movieIDs)
	codes = uniqueNonEmpty(codes)
	if len(movieIDs) == 0 && len(codes) == 0 {
		return nil, nil
	}
	if len(movieIDs) > 500 {
		movieIDs = movieIDs[:500]
	}
	if len(codes) > 500 {
		codes = codes[:500]
	}
	var clauses []string
	var args []any
	if len(movieIDs) > 0 {
		clauses = append(clauses, fmt.Sprintf(`movie_id IN (%s)`, inPlaceholders(len(args)+1, len(movieIDs))))
		for _, id := range movieIDs {
			args = append(args, id)
		}
	}
	if len(codes) > 0 {
		placeholders := inPlaceholders(len(args)+1, len(codes))
		clauses = append(clauses, fmt.Sprintf(`upper(btrim(code)) IN (%s)`, placeholders))
		for _, code := range codes {
			args = append(args, strings.ToUpper(strings.TrimSpace(code)))
		}
	}
	query := `SELECT ` + subscriptionItemColumns + ` FROM subscription_items
		WHERE state IN ('waiting_resource','waiting_delay','pending_review')
		AND (` + strings.Join(clauses, " OR ") + `)
		ORDER BY last_seen_at DESC LIMIT 500`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []subscription.Item{}
	for rows.Next() {
		item, err := scanSubscriptionItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

func (s *Store) SubscriptionItemsByMovieOrCode(ctx context.Context, movieID, code string) ([]subscription.Item, error) {
	movieID = strings.TrimSpace(movieID)
	code = strings.TrimSpace(code)
	if movieID == "" && code == "" {
		return nil, nil
	}
	query := `SELECT ` + subscriptionItemColumns + ` FROM subscription_items WHERE `
	var args []any
	if movieID != "" {
		query += `movie_id = $1`
		args = append(args, movieID)
		if code != "" {
			query += ` OR upper(btrim(code)) = upper(btrim($2))`
			args = append(args, code)
		}
	} else {
		query += `upper(btrim(code)) = upper(btrim($1))`
		args = append(args, code)
	}
	query += ` ORDER BY last_seen_at DESC LIMIT 500`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []subscription.Item{}
	for rows.Next() {
		item, err := scanSubscriptionItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return s.hydrateSubscriptionItems(ctx, out), nil
}

// UpgradeableSubscriptionItemsForMovies returns items already settled in Emby
// for subscriptions that still want higher versions. They are evaluated when a
// new resource enters the pool, exactly like waiting items.
func (s *Store) UpgradeableSubscriptionItemsForMovies(ctx context.Context, movieIDs []string, codes []string) ([]subscription.Item, error) {
	movieIDs = uniqueNonEmpty(movieIDs)
	codes = uniqueNonEmpty(codes)
	if len(movieIDs) == 0 && len(codes) == 0 {
		return nil, nil
	}
	if len(movieIDs) > 500 {
		movieIDs = movieIDs[:500]
	}
	if len(codes) > 500 {
		codes = codes[:500]
	}
	var clauses []string
	var args []any
	if len(movieIDs) > 0 {
		clauses = append(clauses, fmt.Sprintf(`si.movie_id IN (%s)`, inPlaceholders(len(args)+1, len(movieIDs))))
		for _, id := range movieIDs {
			args = append(args, id)
		}
	}
	if len(codes) > 0 {
		placeholders := inPlaceholders(len(args)+1, len(codes))
		clauses = append(clauses, fmt.Sprintf(`upper(btrim(si.code)) IN (%s)`, placeholders))
		for _, code := range codes {
			args = append(args, strings.ToUpper(strings.TrimSpace(code)))
		}
	}
	query := `SELECT ` + qualifiedSubscriptionItemColumns("si") + `
		FROM subscription_items si
		JOIN subscriptions s ON s.id = si.subscription_id
		WHERE si.state IN ('completed','pushed','skipped_emby')
			AND s.enabled = TRUE AND s.state <> 'paused' AND s.upgrade_enabled = TRUE
			AND (` + strings.Join(clauses, " OR ") + `)
		ORDER BY si.last_seen_at DESC LIMIT 500`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []subscription.Item{}
	for rows.Next() {
		item, err := scanSubscriptionItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

// DueDelayedSubscriptionItems lists items whose cooling period has elapsed.
func (s *Store) DueDelayedSubscriptionItems(ctx context.Context, at time.Time, limit int) ([]subscription.Item, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+subscriptionItemColumns+`
		FROM subscription_items
		WHERE state = 'waiting_delay' AND eligible_at IS NOT NULL AND eligible_at <= $1
		ORDER BY eligible_at, item_key LIMIT $2`, at.UTC(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []subscription.Item{}
	for rows.Next() {
		item, err := scanSubscriptionItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

// qualifiedSubscriptionItemColumns is the alias-prefixed select list used when
// subscription_items is joined with subscriptions (both tables hold `state`).
func qualifiedSubscriptionItemColumns(alias string) string {
	return alias + `.subscription_id, ` + alias + `.item_key,
		coalesce(` + alias + `.movie_id,''), coalesce(` + alias + `.resource_id,''),
		` + alias + `.state, coalesce(` + alias + `.code,''), coalesce(` + alias + `.delivery_job_id,''),
		` + alias + `.current_tier, ` + alias + `.desired_tier, ` + alias + `.eligible_at,
		` + alias + `.emby_item_ids_json::text, ` + alias + `.first_seen_at,
		` + alias + `.last_seen_at, ` + alias + `.updated_at, ` + alias + `.metadata_json::text`
}

// MovieHasActiveDelivery reports whether a non-failed delivery job already
// exists for the movie. It prevents a new subscription from downloading the
// same title twice.
func (s *Store) MovieHasActiveDelivery(ctx context.Context, movieID string) (bool, error) {
	movieID = strings.TrimSpace(movieID)
	if movieID == "" {
		return false, nil
	}
	var exists bool
	if err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM delivery_jobs WHERE movie_id = $1 AND state <> 'failed')`,
		movieID).Scan(&exists); err != nil {
		return false, mapError(err)
	}
	return exists, nil
}

// SearchMoviesByEntity finds local catalog rows matching an actor, maker,
// series or production code.
func (s *Store) SearchMoviesByEntity(ctx context.Context, targetType, targetValue string, limit int) ([]domain.Movie, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	targetType = strings.ToLower(strings.TrimSpace(targetType))
	targetValue = strings.TrimSpace(targetValue)
	if targetValue == "" {
		return nil, nil
	}
	var column string
	switch targetType {
	case "movie":
		column = `upper(btrim(normalized_code)) = upper(btrim($1))`
	case "actor":
		column = `lower(coalesce(metadata_json::text,'')) LIKE '%' || lower($1) || '%'`
	case "maker":
		column = `lower(coalesce(maker,'')) LIKE '%' || lower($1) || '%'`
	case "series":
		column = `lower(coalesce(series,'')) LIKE '%' || lower($1) || '%'`
	default:
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, normalized_code, title, description, release_date, duration_minutes,
			rating, rating_count, cover_url, maker, publisher, series, metadata_json::text,
			created_at, updated_at
		FROM movies WHERE `+column+`
		ORDER BY coalesce(release_date,'') DESC, updated_at DESC LIMIT $2`, targetValue, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Movie{}
	for rows.Next() {
		movie, err := scanMovie(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *movie)
	}
	return out, rows.Err()
}

// QueryPoolPreviewCandidates loads a bounded set of recent movies together with
// their resources for a read-only subscription preview.
func (s *Store) QueryPoolPreviewCandidates(ctx context.Context, sub subscription.Subscription, limit int) ([]domain.Movie, map[string][]domain.Resource, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	movies := []domain.Movie{}
	switch sub.Kind {
	case subscription.KindMovie:
		target := sub.TargetValue
		if target == "" && len(sub.Conditions.Codes) > 0 {
			target = sub.Conditions.Codes[0]
		}
		if target != "" {
			if movie, err := s.MovieByCode(ctx, target); err == nil {
				movies = append(movies, *movie)
			} else if !errors.Is(err, ErrNotFound) {
				return nil, nil, err
			}
		}
	case subscription.KindActor, subscription.KindMaker, subscription.KindSeries:
		target := sub.TargetValue
		if target == "" {
			switch sub.Kind {
			case subscription.KindActor:
				if len(sub.Conditions.Actors) > 0 {
					target = sub.Conditions.Actors[0]
				}
			case subscription.KindMaker:
				if len(sub.Conditions.Makers) > 0 {
					target = sub.Conditions.Makers[0]
				}
			case subscription.KindSeries:
				if len(sub.Conditions.Series) > 0 {
					target = sub.Conditions.Series[0]
				}
			}
		}
		found, err := s.SearchMoviesByEntity(ctx, sub.Kind, target, limit*2)
		if err != nil {
			return nil, nil, err
		}
		movies = append(movies, found...)
	}
	if len(movies) == 0 && sub.Kind != subscription.KindMovie {
		recent, err := s.recentMoviesWithResources(ctx, limit*2)
		if err != nil {
			return nil, nil, err
		}
		movies = recent
	}
	if len(movies) > limit*2 {
		movies = movies[:limit*2]
	}
	resourceMap := map[string][]domain.Resource{}
	for _, movie := range movies {
		resources, err := s.ResourcesForMovie(ctx, movie.ID)
		if err != nil {
			return nil, nil, err
		}
		resourceMap[movie.ID] = resources
	}
	return movies, resourceMap, nil
}

func (s *Store) recentMoviesWithResources(ctx context.Context, limit int) ([]domain.Movie, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, normalized_code, title, description, release_date, duration_minutes,
			rating, rating_count, cover_url, maker, publisher, series, metadata_json::text,
			created_at, updated_at
		FROM movies m
		WHERE EXISTS (SELECT 1 FROM resources r WHERE r.movie_id = m.id)
		ORDER BY m.updated_at DESC, m.id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Movie{}
	for rows.Next() {
		movie, err := scanMovie(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *movie)
	}
	return out, rows.Err()
}

func inPlaceholders(start, count int) string {
	if count <= 0 {
		return ""
	}
	parts := make([]string, 0, count)
	for index := 0; index < count; index++ {
		parts = append(parts, fmt.Sprintf("$%d", start+index))
	}
	return strings.Join(parts, ",")
}

func uniqueNonEmpty(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}
