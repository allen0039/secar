package store

import (
	"context"
	"encoding/json"

	"mgb-light/internal/tasks"
)

func (s *Store) SaveTaskLog(ctx context.Context, log tasks.Log) error {
	operation := log.Task
	operation.Result = nil
	summary, err := json.Marshal(operation)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(log.Timeline)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(
		current_database() || ':' || current_schema() || ':task-logs', 0))`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO task_logs(id, finished_at, summary, timeline)
		VALUES ($1, $2, $3::jsonb, $4::jsonb)
		ON CONFLICT (id) DO NOTHING`, operation.ID, operation.FinishedAt, string(summary), string(payload)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM task_logs WHERE id IN (
		SELECT id FROM task_logs ORDER BY finished_at DESC, id DESC OFFSET $1
	)`, tasks.DefaultCompletedLimit); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) TaskLog(ctx context.Context, id string) (tasks.Log, error) {
	var summary, payload []byte
	err := s.db.QueryRowContext(ctx, `SELECT summary, timeline FROM task_logs WHERE id = $1`, id).Scan(&summary, &payload)
	if err != nil {
		return tasks.Log{}, mapError(err)
	}
	var operation tasks.Operation
	if err := json.Unmarshal(summary, &operation); err != nil {
		return tasks.Log{}, err
	}
	var line tasks.Timeline
	if err := json.Unmarshal(payload, &line); err != nil {
		return tasks.Log{}, err
	}
	return tasks.Log{Task: operation, Timeline: line}, nil
}

func (s *Store) RecentTaskSummaries(ctx context.Context) ([]tasks.Operation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT summary FROM task_logs
		ORDER BY finished_at DESC, id DESC LIMIT $1`, tasks.DefaultCompletedLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var operations []tasks.Operation
	for rows.Next() {
		var summary []byte
		if err := rows.Scan(&summary); err != nil {
			return nil, err
		}
		var operation tasks.Operation
		if err := json.Unmarshal(summary, &operation); err != nil {
			return nil, err
		}
		operations = append(operations, operation)
	}
	return operations, rows.Err()
}
