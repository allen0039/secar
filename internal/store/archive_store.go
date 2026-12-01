package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// ArchiveRule describes one watch folder. Passwords never live here; they are
// read from encrypted settings at run time.
type ArchiveRule struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	WatchPath     string    `json:"watch_path"`
	OutputPath    string    `json:"output_path"`
	Enabled       bool      `json:"enabled"`
	MinAgeSeconds int       `json:"min_age_seconds"`
	DeleteAfterOK bool      `json:"delete_after_ok"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// ArchiveRun is one execution of one rule, kept for operator review.
type ArchiveRun struct {
	ID         string          `json:"id"`
	RuleID     string          `json:"rule_id,omitempty"`
	RuleName   string          `json:"rule_name"`
	Status     string          `json:"status"`
	Scanned    int             `json:"scanned"`
	Extracted  int             `json:"extracted"`
	Failed     int             `json:"failed"`
	BytesTotal int64           `json:"bytes_total"`
	ErrorKind  string          `json:"error_kind,omitempty"`
	ErrorText  string          `json:"error_text,omitempty"`
	Detail     json.RawMessage `json:"detail,omitempty"`
	StartedAt  time.Time       `json:"started_at"`
	FinishedAt *time.Time      `json:"finished_at,omitempty"`
}

func (r *ArchiveRule) Validate() error {
	if r == nil {
		return errors.New("archive rule is required")
	}
	if strings.TrimSpace(r.ID) == "" {
		return errors.New("archive rule id is required")
	}
	if strings.TrimSpace(r.Name) == "" {
		return errors.New("archive rule name is required")
	}
	if strings.TrimSpace(r.WatchPath) == "" {
		return errors.New("archive watch path is required")
	}
	if strings.TrimSpace(r.OutputPath) == "" {
		return errors.New("archive output path is required")
	}
	if r.MinAgeSeconds < 0 {
		return errors.New("archive min age cannot be negative")
	}
	return nil
}

func (s *Store) SaveArchiveRule(ctx context.Context, rule *ArchiveRule) error {
	if err := rule.Validate(); err != nil {
		return err
	}
	t := now()
	if rule.CreatedAt.IsZero() {
		rule.CreatedAt = t
	}
	rule.UpdatedAt = t
	// 0 means "extract as soon as it appears"; it is a valid explicit choice,
	// so no default is applied here. Callers that want a grace period set it.
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO archive_rules(id, name, watch_path, output_path, enabled,
			min_age_seconds, delete_after_ok, created_at, updated_at)
		VALUES($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name,
			watch_path=excluded.watch_path, output_path=excluded.output_path,
			enabled=excluded.enabled, min_age_seconds=excluded.min_age_seconds,
			delete_after_ok=excluded.delete_after_ok, updated_at=excluded.updated_at
	`, rule.ID, rule.Name, rule.WatchPath, rule.OutputPath, rule.Enabled,
		rule.MinAgeSeconds, rule.DeleteAfterOK, rule.CreatedAt.UTC(), rule.UpdatedAt.UTC())
	return mapError(err)
}

func (s *Store) ListArchiveRules(ctx context.Context) ([]ArchiveRule, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, watch_path, output_path, enabled, min_age_seconds,
			delete_after_ok, created_at, updated_at
		FROM archive_rules ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ArchiveRule{}
	for rows.Next() {
		var rule ArchiveRule
		if err := rows.Scan(&rule.ID, &rule.Name, &rule.WatchPath, &rule.OutputPath,
			&rule.Enabled, &rule.MinAgeSeconds, &rule.DeleteAfterOK,
			&rule.CreatedAt, &rule.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, rule)
	}
	return out, rows.Err()
}

func (s *Store) ArchiveRuleByID(ctx context.Context, id string) (*ArchiveRule, error) {
	var rule ArchiveRule
	err := s.db.QueryRowContext(ctx, `
		SELECT id, name, watch_path, output_path, enabled, min_age_seconds,
			delete_after_ok, created_at, updated_at
		FROM archive_rules WHERE id=$1`, id).Scan(&rule.ID, &rule.Name, &rule.WatchPath,
		&rule.OutputPath, &rule.Enabled, &rule.MinAgeSeconds, &rule.DeleteAfterOK,
		&rule.CreatedAt, &rule.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &rule, nil
}

func (s *Store) DeleteArchiveRule(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM archive_rules WHERE id=$1`, id)
	if err != nil {
		return mapError(err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) CreateArchiveRun(ctx context.Context, run *ArchiveRun) error {
	if run == nil || strings.TrimSpace(run.ID) == "" {
		return errors.New("archive run id is required")
	}
	if run.StartedAt.IsZero() {
		run.StartedAt = now()
	}
	if strings.TrimSpace(run.Status) == "" {
		run.Status = "running"
	}
	detail := run.Detail
	if len(detail) == 0 {
		detail = json.RawMessage("[]")
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO archive_runs(id, rule_id, rule_name, status, scanned, extracted,
			failed, bytes_total, error_kind, error_text, detail_json, started_at, finished_at)
		VALUES($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, $12, $13)
	`, run.ID, nullable(run.RuleID), run.RuleName, run.Status, run.Scanned,
		run.Extracted, run.Failed, run.BytesTotal, run.ErrorKind, run.ErrorText,
		string(detail), run.StartedAt.UTC(), run.FinishedAt)
	return mapError(err)
}

func (s *Store) FinishArchiveRun(ctx context.Context, run *ArchiveRun) error {
	if run == nil || strings.TrimSpace(run.ID) == "" {
		return errors.New("archive run id is required")
	}
	detail := run.Detail
	if len(detail) == 0 {
		detail = json.RawMessage("[]")
	}
	finished := run.FinishedAt
	var finishedValue any
	if finished != nil {
		value := finished.UTC()
		finishedValue = value
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE archive_runs SET status=$2, scanned=$3, extracted=$4, failed=$5,
			bytes_total=$6, error_kind=$7, error_text=$8, detail_json=$9::jsonb,
			finished_at=$10
		WHERE id=$1
	`, run.ID, run.Status, run.Scanned, run.Extracted, run.Failed, run.BytesTotal,
		run.ErrorKind, run.ErrorText, string(detail), finishedValue)
	return mapError(err)
}

func (s *Store) ListArchiveRuns(ctx context.Context, limit int) ([]ArchiveRun, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, coalesce(rule_id,''), rule_name, status, scanned, extracted,
			failed, bytes_total, error_kind, error_text, detail_json::text,
			started_at, finished_at
		FROM archive_runs ORDER BY started_at DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ArchiveRun{}
	for rows.Next() {
		var run ArchiveRun
		var detail string
		if err := rows.Scan(&run.ID, &run.RuleID, &run.RuleName, &run.Status,
			&run.Scanned, &run.Extracted, &run.Failed, &run.BytesTotal,
			&run.ErrorKind, &run.ErrorText, &detail, &run.StartedAt,
			&run.FinishedAt); err != nil {
			return nil, err
		}
		run.Detail = json.RawMessage(detail)
		out = append(out, run)
	}
	return out, rows.Err()
}

// ArchiveSeen reports whether a fingerprint was already processed.
func (s *Store) ArchiveSeen(ctx context.Context, fingerprint string) (bool, error) {
	var exists bool
	if err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM archive_processed WHERE fingerprint=$1)`,
		fingerprint).Scan(&exists); err != nil {
		return false, err
	}
	return exists, nil
}

// MarkArchiveProcessed records a ledger entry. Recording a failure keeps the
// same archive from being retried on every scheduler tick; delete the row to
// force a retry.
func (s *Store) MarkArchiveProcessed(ctx context.Context, fingerprint, path, ruleID string, size int64, status, errorKind string) error {
	if strings.TrimSpace(fingerprint) == "" {
		return errors.New("archive fingerprint is required")
	}
	if strings.TrimSpace(status) == "" {
		status = "extracted"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO archive_processed(fingerprint, path, rule_id, size_bytes, status,
			error_kind, created_at)
		VALUES($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT(fingerprint) DO UPDATE SET path=excluded.path,
			rule_id=excluded.rule_id, size_bytes=excluded.size_bytes,
			status=excluded.status, error_kind=excluded.error_kind,
			created_at=excluded.created_at
	`, fingerprint, path, ruleID, size, status, errorKind, now())
	return mapError(err)
}
