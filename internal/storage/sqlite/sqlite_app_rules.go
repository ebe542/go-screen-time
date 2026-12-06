package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ebe542/go-screen-time/internal/policy"
)

// InsertAppRule stores a new rule and rejects an existing child and app ID pair.
func (l *Ledger) InsertAppRule(rule policy.StoredAppRule) error {
	if strings.TrimSpace(rule.ChildID) == "" || strings.TrimSpace(rule.AppID) == "" {
		return errors.New("app rule requires a child ID and app ID")
	}
	if !json.Valid([]byte(rule.Definition)) {
		return errors.New("app rule requires a valid JSON definition")
	}

	_, err := l.db.Exec(`
		INSERT INTO app_rules (child_id, app_id, definition)
		VALUES (?, ?, ?)
	`, rule.ChildID, rule.AppID, rule.Definition)
	if err != nil {
		return fmt.Errorf("insert app rule: %w", err)
	}
	return nil
}

// AppRules returns the stored rules ordered by child ID and app ID.
func (l *Ledger) AppRules() ([]policy.StoredAppRule, error) {
	rows, err := l.db.Query(`
		SELECT child_id, app_id, definition
		FROM app_rules
		ORDER BY child_id, rowid
	`)
	if err != nil {
		return nil, fmt.Errorf("query app rules: %w", err)
	}
	defer rows.Close()

	var result []policy.StoredAppRule
	for rows.Next() {
		var rule policy.StoredAppRule
		if err := rows.Scan(&rule.ChildID, &rule.AppID, &rule.Definition); err != nil {
			return nil, fmt.Errorf("read app rule: %w", err)
		}
		result = append(result, rule)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read app rules: %w", err)
	}
	return result, nil
}

// DeleteAppRule removes a stored app rule and its limit override atomically.
func (l *Ledger) DeleteAppRule(childID, appID string) error {
	return l.withTx(func(tx *sql.Tx) error {
		result, err := tx.Exec(`
			DELETE FROM app_rules WHERE child_id = ? AND app_id = ?
		`, childID, appID)
		if err != nil {
			return fmt.Errorf("delete app rule: %w", err)
		}
		count, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("check deleted app rule: %w", err)
		}
		if count != 1 {
			return errors.New("stored app rule not found")
		}

		_, err = tx.Exec(`
			DELETE FROM app_limit_overrides WHERE child_id = ? AND app_id = ?
		`, childID, appID)
		if err != nil {
			return fmt.Errorf("delete app limit override: %w", err)
		}
		return nil
	})
}

// UpdateAppRule replaces a stored rule and removes its previous limit override.
func (l *Ledger) UpdateAppRule(rule policy.StoredAppRule) error {
	if strings.TrimSpace(rule.ChildID) == "" || strings.TrimSpace(rule.AppID) == "" ||
		!json.Valid([]byte(rule.Definition)) {
		return errors.New("app rule requires a child ID, app ID and valid JSON definition")
	}

	return l.withTx(func(tx *sql.Tx) error {
		result, err := tx.Exec(`
			UPDATE app_rules SET definition = ?
			WHERE child_id = ? AND app_id = ?
		`, rule.Definition, rule.ChildID, rule.AppID)
		if err != nil {
			return fmt.Errorf("update app rule: %w", err)
		}
		count, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("check updated app rule: %w", err)
		}
		if count != 1 {
			return errors.New("stored app rule not found")
		}

		_, err = tx.Exec(`
			DELETE FROM app_limit_overrides WHERE child_id = ? AND app_id = ?
		`, rule.ChildID, rule.AppID)
		if err != nil {
			return fmt.Errorf("delete previous app limit override: %w", err)
		}
		return nil
	})
}
