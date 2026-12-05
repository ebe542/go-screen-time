package sqlite

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ebe542/go-screen-time/internal/policy"
)

// SaveAppLimitOverride inserts or replaces the daily limit for one child and app.
func (l *Ledger) SaveAppLimitOverride(childID, appID string, limit time.Duration) error {
	if strings.TrimSpace(childID) == "" || strings.TrimSpace(appID) == "" {
		return errors.New("app limit override requires a child ID and app ID")
	}
	if limit < 0 {
		return errors.New("app limit override must not be negative")
	}

	_, err := l.db.Exec(`
		INSERT INTO app_limit_overrides (child_id, app_id, limit_ns)
		VALUES (?, ?, ?)
		ON CONFLICT (child_id, app_id) DO UPDATE SET
			limit_ns = excluded.limit_ns
	`, childID, appID, int64(limit))
	if err != nil {
		return fmt.Errorf("save app limit override: %w", err)
	}
	return nil
}

// AppLimitOverrides returns the saved limits ordered by child ID and app ID.
func (l *Ledger) AppLimitOverrides() ([]policy.AppLimitOverride, error) {
	rows, err := l.db.Query(`
		SELECT child_id, app_id, limit_ns
		FROM app_limit_overrides
		ORDER BY child_id, app_id
	`)
	if err != nil {
		return nil, fmt.Errorf("query app limit overrides: %w", err)
	}
	defer rows.Close()

	var result []policy.AppLimitOverride
	for rows.Next() {
		var entry policy.AppLimitOverride
		var limitNS int64
		if err := rows.Scan(&entry.ChildID, &entry.AppID, &limitNS); err != nil {
			return nil, fmt.Errorf("read app limit override: %w", err)
		}
		entry.Limit = time.Duration(limitNS)
		result = append(result, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read app limit overrides: %w", err)
	}
	return result, nil
}

// DeleteAppLimitOverride removes the override for one child and app.
func (l *Ledger) DeleteAppLimitOverride(childID, appID string) error {
	if strings.TrimSpace(childID) == "" || strings.TrimSpace(appID) == "" {
		return errors.New("app limit override requires a child ID and app ID")
	}

	_, err := l.db.Exec(`
		DELETE FROM app_limit_overrides
		WHERE child_id = ? AND app_id = ?
	`, childID, appID)
	if err != nil {
		return fmt.Errorf("delete app limit override: %w", err)
	}
	return nil
}
