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
	"mgb-light/internal/quality"
)

const upgradeCleanupColumns = `uc.id, coalesce(uc.subscription_id,''),
	uc.subscription_item_key, coalesce(uc.movie_id,''), coalesce(uc.code,''),
	uc.old_tier, uc.new_tier, coalesce(uc.old_resource_id,''), coalesce(uc.new_resource_id,''),
	coalesce(uc.old_delivery_job_id,''), coalesce(uc.new_delivery_job_id,''),
	uc.old_emby_ids_json::text, uc.new_emby_ids_json::text,
	uc.old_emby_paths_json::text, uc.new_emby_paths_json::text,
	coalesce(uc.old_cd2_path,''), coalesce(uc.new_cd2_path,''), coalesce(uc.new_path_token,''),
	coalesce(uc.old_qb_hash,''), coalesce(uc.connection_fingerprint,''),
	uc.library_ids_json::text,
	uc.mode, uc.status, uc.cleanup_report_json::text, coalesce(uc.error_text,''),
	uc.created_at, uc.verified_at, uc.executed_at, uc.updated_at,
	coalesce(m.title,''), coalesce(s.name,'')`

func scanUpgradeCleanup(row rowScanner) (*domain.UpgradeCleanup, error) {
	var item domain.UpgradeCleanup
	var oldEmbyIDs, newEmbyIDs, oldPaths, newPaths, report, libraryIDs string
	var verifiedAt, executedAt sql.NullTime
	if err := row.Scan(&item.ID, &item.SubscriptionID, &item.SubscriptionItemKey,
		&item.MovieID, &item.Code, &item.OldTier, &item.NewTier,
		&item.OldResourceID, &item.NewResourceID, &item.OldDeliveryJobID,
		&item.NewDeliveryJobID, &oldEmbyIDs, &newEmbyIDs, &oldPaths, &newPaths,
		&item.OldCD2Path, &item.NewCD2Path, &item.NewPathToken, &item.OldQBHash,
		&item.ConnectionFingerprint, &libraryIDs, &item.Mode,
		&item.Status, &report, &item.Error, &item.CreatedAt, &verifiedAt,
		&executedAt, &item.UpdatedAt, &item.MovieTitle, &item.SubscriptionName); err != nil {
		return nil, mapError(err)
	}
	_ = json.Unmarshal([]byte(libraryIDs), &item.LibraryIDs)
	if verifiedAt.Valid {
		value := verifiedAt.Time
		item.VerifiedAt = &value
	}
	if executedAt.Valid {
		value := executedAt.Time
		item.ExecutedAt = &value
	}
	_ = json.Unmarshal([]byte(oldEmbyIDs), &item.OldEmbyIDs)
	_ = json.Unmarshal([]byte(newEmbyIDs), &item.NewEmbyIDs)
	_ = json.Unmarshal([]byte(oldPaths), &item.OldEmbyPaths)
	_ = json.Unmarshal([]byte(newPaths), &item.NewEmbyPaths)
	_ = json.Unmarshal([]byte(report), &item.CleanupReport)
	decorateUpgradeCleanup(&item)
	return &item, nil
}

func decorateUpgradeCleanup(item *domain.UpgradeCleanup) {
	item.OldTierLabel = quality.TierLabel(quality.Tier(item.OldTier))
	item.NewTierLabel = quality.TierLabel(quality.Tier(item.NewTier))
}

func upgradeTimeValue(value *time.Time) any {
	if value == nil {
		return nil
	}
	return value.UTC()
}

// CreateUpgradeCleanup persists a new upgrade job. Every version snapshot is
// written together so a later executor never has to guess what the old version
// looked like.
func (s *Store) CreateUpgradeCleanup(ctx context.Context, item *domain.UpgradeCleanup) error {
	if item == nil || strings.TrimSpace(item.MovieID) == "" {
		return errors.New("upgrade cleanup requires a movie id")
	}
	if item.ID == "" {
		item.ID = stableID("upgc", item.SubscriptionID, item.MovieID,
			item.OldDeliveryJobID, item.NewDeliveryJobID, time.Now().UTC().Format(time.RFC3339Nano))
	}
	if strings.TrimSpace(item.Status) == "" {
		item.Status = domain.UpgradeWaitingEmby
	}
	if strings.TrimSpace(item.Mode) == "" {
		item.Mode = "default"
	}
	t := now()
	if item.CreatedAt.IsZero() {
		item.CreatedAt = t
	}
	item.UpdatedAt = t
	oldEmbyIDs, _ := json.Marshal(nonNilStrings(item.OldEmbyIDs))
	newEmbyIDs, _ := json.Marshal(nonNilStrings(item.NewEmbyIDs))
	oldPaths, _ := json.Marshal(nonNilStrings(item.OldEmbyPaths))
	newPaths, _ := json.Marshal(nonNilStrings(item.NewEmbyPaths))
	libraryIDs, _ := json.Marshal(nonNilStrings(item.LibraryIDs))
	report, _ := json.Marshal(nonNilMap(item.CleanupReport))
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO upgrade_cleanups(id, subscription_id, subscription_item_key, movie_id,
			code, old_tier, new_tier, old_resource_id, new_resource_id, old_delivery_job_id,
			new_delivery_job_id, old_emby_ids_json, new_emby_ids_json, old_emby_paths_json,
			new_emby_paths_json, old_cd2_path, new_cd2_path, new_path_token, old_qb_hash,
			connection_fingerprint, library_ids_json, mode, status,
			cleanup_report_json, error_text, created_at, verified_at, executed_at, updated_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12::jsonb,$13::jsonb,$14::jsonb,
			$15::jsonb,$16,$17,$18,$19,$20,$21::jsonb,$22,$23,$24::jsonb,$25,$26,$27,$28,$29)
	`, item.ID, nullable(item.SubscriptionID), item.SubscriptionItemKey, nullable(item.MovieID),
		item.Code, item.OldTier, item.NewTier, nullable(item.OldResourceID),
		nullable(item.NewResourceID), nullable(item.OldDeliveryJobID), nullable(item.NewDeliveryJobID),
		string(oldEmbyIDs), string(newEmbyIDs), string(oldPaths), string(newPaths),
		item.OldCD2Path, item.NewCD2Path, item.NewPathToken, item.OldQBHash,
		strings.TrimSpace(item.ConnectionFingerprint), string(libraryIDs), item.Mode, item.Status,
		string(report), item.Error, item.CreatedAt.UTC(), upgradeTimeValue(item.VerifiedAt),
		upgradeTimeValue(item.ExecutedAt), item.UpdatedAt.UTC())
	return mapError(err)
}

// UpdateUpgradeCleanup writes the mutable columns (verification, status and the
// per-layer report) without touching the immutable version snapshot.
func (s *Store) UpdateUpgradeCleanup(ctx context.Context, item *domain.UpgradeCleanup) error {
	if item == nil || strings.TrimSpace(item.ID) == "" {
		return errors.New("upgrade cleanup id is required")
	}
	item.UpdatedAt = now()
	newEmbyIDs, _ := json.Marshal(nonNilStrings(item.NewEmbyIDs))
	newPaths, _ := json.Marshal(nonNilStrings(item.NewEmbyPaths))
	report, _ := json.Marshal(nonNilMap(item.CleanupReport))
	_, err := s.db.ExecContext(ctx, `
		UPDATE upgrade_cleanups SET new_emby_ids_json=$2::jsonb, new_emby_paths_json=$3::jsonb,
			status=$4, mode=$5, cleanup_report_json=$6::jsonb, error_text=$7,
			verified_at=$8, executed_at=$9, updated_at=$10
		WHERE id=$1
	`, item.ID, string(newEmbyIDs), string(newPaths), item.Status, item.Mode,
		string(report), item.Error, upgradeTimeValue(item.VerifiedAt),
		upgradeTimeValue(item.ExecutedAt), item.UpdatedAt.UTC())
	return mapError(err)
}

func (s *Store) UpgradeCleanupByID(ctx context.Context, id string) (*domain.UpgradeCleanup, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+upgradeCleanupColumns+`
		FROM upgrade_cleanups uc
		LEFT JOIN movies m ON m.id = uc.movie_id
		LEFT JOIN subscriptions s ON s.id = uc.subscription_id
		WHERE uc.id = $1`, id)
	return scanUpgradeCleanup(row)
}

func (s *Store) ListUpgradeCleanups(ctx context.Context, status string, limit int) ([]domain.UpgradeCleanup, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	query := `SELECT ` + upgradeCleanupColumns + `
		FROM upgrade_cleanups uc
		LEFT JOIN movies m ON m.id = uc.movie_id
		LEFT JOIN subscriptions s ON s.id = uc.subscription_id`
	args := []any{}
	if value := strings.TrimSpace(status); value != "" {
		query += ` WHERE uc.status = $1`
		args = append(args, value)
	}
	query += ` ORDER BY uc.updated_at DESC, uc.id LIMIT $` + strconv.Itoa(len(args)+1)
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.UpgradeCleanup{}
	for rows.Next() {
		item, err := scanUpgradeCleanup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

// PendingUpgradesForMovie returns the upgrade jobs still waiting for the new
// version to show up in Emby for a movie (or a code, when the movie is not
// linked yet).
func (s *Store) PendingUpgradesForMovie(ctx context.Context, movieID, code string) ([]domain.UpgradeCleanup, error) {
	movieID = strings.TrimSpace(movieID)
	code = strings.TrimSpace(code)
	if movieID == "" && code == "" {
		return nil, nil
	}
	query := `SELECT ` + upgradeCleanupColumns + `
		FROM upgrade_cleanups uc
		LEFT JOIN movies m ON m.id = uc.movie_id
		LEFT JOIN subscriptions s ON s.id = uc.subscription_id
		WHERE uc.status = 'waiting_emby' AND (`
	args := []any{}
	if movieID != "" {
		args = append(args, movieID)
		query += `uc.movie_id = $1`
		if code != "" {
			args = append(args, code)
			query += ` OR upper(btrim(uc.code)) = upper(btrim($2))`
		}
	} else {
		args = append(args, code)
		query += `upper(btrim(uc.code)) = upper(btrim($1))`
	}
	query += `) ORDER BY uc.created_at LIMIT 50`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.UpgradeCleanup{}
	for rows.Next() {
		item, err := scanUpgradeCleanup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

// HasActiveUpgradeForMovie reports whether a cleanup is already in flight so a
// second resource ingest cannot start a parallel upgrade.
func (s *Store) HasActiveUpgradeForMovie(ctx context.Context, movieID string) (bool, error) {
	movieID = strings.TrimSpace(movieID)
	if movieID == "" {
		return false, nil
	}
	var exists bool
	if err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM upgrade_cleanups
			WHERE movie_id = $1 AND status IN ('waiting_emby','pending_confirm','cleaning'))`,
		movieID).Scan(&exists); err != nil {
		return false, mapError(err)
	}
	return exists, nil
}

func (s *Store) UpgradeCleanupCounts(ctx context.Context) (domain.UpgradeCleanupCounts, error) {
	var counts domain.UpgradeCleanupCounts
	rows, err := s.db.QueryContext(ctx, `
		SELECT status, count(*) FROM upgrade_cleanups GROUP BY status`)
	if err != nil {
		return counts, err
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return counts, err
		}
		counts.Total += count
		switch status {
		case domain.UpgradeWaitingEmby:
			counts.WaitingEmby += count
		case domain.UpgradePendingConfirm:
			counts.PendingConfirm += count
		case domain.UpgradeCleaning:
			counts.Cleaning += count
		case domain.UpgradeCompleted:
			counts.Completed += count
		case domain.UpgradePartialFailed:
			counts.PartialFailed += count
		case domain.UpgradeDismissed:
			counts.Dismissed += count
		case domain.UpgradeFailed:
			counts.Failed += count
		}
	}
	return counts, rows.Err()
}

// UpgradeBySubscriptionItem returns the most recent upgrade for one item, used
// by the console item drawer.
func (s *Store) UpgradeBySubscriptionItem(ctx context.Context, subscriptionID, itemKey string) (*domain.UpgradeCleanup, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+upgradeCleanupColumns+`
		FROM upgrade_cleanups uc
		LEFT JOIN movies m ON m.id = uc.movie_id
		LEFT JOIN subscriptions s ON s.id = uc.subscription_id
		WHERE uc.subscription_id = $1 AND uc.subscription_item_key = $2
		ORDER BY uc.created_at DESC LIMIT 1`, subscriptionID, itemKey)
	return scanUpgradeCleanup(row)
}
