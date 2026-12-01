package store

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"mgb-light/internal/domain"
	"mgb-light/internal/rules"
)

func (s *Store) SavePushRule(ctx context.Context, rule *rules.Rule) error {
	if rule == nil {
		return errors.New("push rule is required")
	}
	if rule.Priority == 0 {
		rule.Priority = 100
	}
	if err := rule.Validate(); err != nil {
		return err
	}
	conditions, err := json.Marshal(rule.Conditions)
	if err != nil {
		return err
	}
	t := now()
	if rule.CreatedAt.IsZero() {
		rule.CreatedAt = t
	}
	rule.UpdatedAt = t
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO push_rules(id, name, enabled, priority, conditions_json, target,
			save_path, auto_apply, notify_telegram, created_at, updated_at)
		VALUES($1, $2, $3, $4, $5::jsonb, $6, $7, $8, $9, $10, $11)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, enabled=excluded.enabled,
			priority=excluded.priority, conditions_json=excluded.conditions_json,
			target=excluded.target, save_path=excluded.save_path,
			auto_apply=excluded.auto_apply, notify_telegram=excluded.notify_telegram,
			updated_at=excluded.updated_at
	`, rule.ID, rule.Name, rule.Enabled, rule.Priority, string(conditions),
		strings.ToLower(strings.TrimSpace(rule.Target)), nullable(rule.SavePath),
		rule.AutoApply, rule.Notify, rule.CreatedAt.UTC(), rule.UpdatedAt.UTC())
	return mapError(err)
}

func (s *Store) ListPushRules(ctx context.Context) ([]rules.Rule, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, enabled, priority, conditions_json::text, target,
			coalesce(save_path,''), auto_apply, notify_telegram, created_at, updated_at
		FROM push_rules ORDER BY priority, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []rules.Rule{}
	for rows.Next() {
		rule, err := scanPushRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *rule)
	}
	return out, rows.Err()
}

func (s *Store) PushRuleByID(ctx context.Context, id string) (*rules.Rule, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, enabled, priority, conditions_json::text, target,
			coalesce(save_path,''), auto_apply, notify_telegram, created_at, updated_at
		FROM push_rules WHERE id = $1`, id)
	return scanPushRule(row)
}

func scanPushRule(row rowScanner) (*rules.Rule, error) {
	var rule rules.Rule
	var conditions string
	if err := row.Scan(&rule.ID, &rule.Name, &rule.Enabled, &rule.Priority,
		&conditions, &rule.Target, &rule.SavePath, &rule.AutoApply, &rule.Notify,
		&rule.CreatedAt, &rule.UpdatedAt); err != nil {
		return nil, mapError(err)
	}
	if err := json.Unmarshal([]byte(conditions), &rule.Conditions); err != nil {
		return nil, err
	}
	return &rule, nil
}

func (s *Store) DeletePushRule(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM push_rules WHERE id = $1`, id)
	if err != nil {
		return mapError(err)
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

type PushRuleRun struct {
	ID            string    `json:"id"`
	RuleID        string    `json:"rule_id"`
	MovieID       string    `json:"movie_id"`
	ResourceID    string    `json:"resource_id"`
	Matched       bool      `json:"matched"`
	Reasons       []string  `json:"reasons,omitempty"`
	Action        string    `json:"action"`
	DeliveryJobID string    `json:"delivery_job_id,omitempty"`
	Error         string    `json:"error,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

func (s *Store) RecordPushRuleRun(ctx context.Context, run PushRuleRun) error {
	if run.ID == "" {
		run.ID = stableID("pushrun", run.RuleID, run.MovieID, run.ResourceID,
			strconv.FormatInt(time.Now().UTC().UnixNano(), 10))
	}
	if run.CreatedAt.IsZero() {
		run.CreatedAt = now()
	}
	reasons, _ := json.Marshal(run.Reasons)
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO push_rule_runs(id, rule_id, movie_id, resource_id, matched,
			reasons_json, action, delivery_job_id, error_text, created_at)
		VALUES($1, $2, $3, $4, $5, $6::jsonb, $7, $8, $9, $10)
		ON CONFLICT(id) DO NOTHING
	`, run.ID, run.RuleID, run.MovieID, run.ResourceID, run.Matched, string(reasons),
		run.Action, nullable(run.DeliveryJobID), nullable(run.Error), run.CreatedAt.UTC())
	return mapError(err)
}

func (s *Store) PushRuleRuns(ctx context.Context, movieID string, limit int) ([]PushRuleRun, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	query := `
		SELECT id, rule_id, movie_id, resource_id, matched, reasons_json::text,
			action, coalesce(delivery_job_id,''), coalesce(error_text,''), created_at
		FROM push_rule_runs`
	args := []any{limit}
	if trimmed := strings.TrimSpace(movieID); trimmed != "" {
		// The placeholder order must match the argument order: $1 is the
		// LIMIT, $2 is the movie filter, so args must be {limit, movieID}.
		query += ` WHERE movie_id = $2`
		args = []any{limit, trimmed}
	}
	query += ` ORDER BY created_at DESC LIMIT $1`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PushRuleRun{}
	for rows.Next() {
		var run PushRuleRun
		var reasons string
		if err := rows.Scan(&run.ID, &run.RuleID, &run.MovieID, &run.ResourceID,
			&run.Matched, &reasons, &run.Action, &run.DeliveryJobID,
			&run.Error, &run.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(reasons), &run.Reasons)
		out = append(out, run)
	}
	return out, rows.Err()
}

func (s *Store) MovieResourcesForPush(ctx context.Context, movieID string) (domain.Movie, []domain.Resource, error) {
	movie, err := s.MovieByID(ctx, movieID)
	if err != nil {
		return domain.Movie{}, nil, err
	}
	resources, err := s.ResourcesForMovie(ctx, movieID)
	if err != nil {
		return domain.Movie{}, nil, err
	}
	return *movie, resources, nil
}
