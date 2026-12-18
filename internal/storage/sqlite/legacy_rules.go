package sqlite

import (
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/ebe542/go-screen-time/internal/policy"
)

type ruleQuerier interface {
	Query(string, ...any) (*sql.Rows, error)
}

// ReadLegacyRules reads saved app rules and overrides without modifying the ledger.
func ReadLegacyRules(path string) ([]policy.StoredAppRule, []policy.AppLimitOverride, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve legacy usage database path: %w", err)
	}
	slashPath := filepath.ToSlash(absolute)
	if !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	dsn := url.URL{
		Scheme:   "file",
		Path:     slashPath,
		RawQuery: url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(5000)"}}.Encode(),
	}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, nil, fmt.Errorf("open legacy usage database: %w", err)
	}
	defer db.Close()

	tx, err := db.Begin()
	if err != nil {
		return nil, nil, fmt.Errorf("read legacy usage database: %w", err)
	}
	defer tx.Rollback()

	apps, err := readAppRules(tx)
	if err != nil {
		return nil, nil, err
	}
	overrides, err := readAppLimitOverrides(tx)
	if err != nil {
		return nil, nil, err
	}
	return apps, overrides, tx.Commit()
}

func readAppRules(db ruleQuerier) ([]policy.StoredAppRule, error) {
	rows, err := db.Query(`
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

func readAppLimitOverrides(db ruleQuerier) ([]policy.AppLimitOverride, error) {
	rows, err := db.Query(`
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
