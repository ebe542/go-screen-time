package sqlite

import (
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
