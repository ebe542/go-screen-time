package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/ebe542/go-screen-time/internal/managedapps"
)

// RuleDatabase stores the broker's child policy separately from recorded usage.
type RuleDatabase struct {
	db *sql.DB
}

// OpenRuleDatabase opens or creates a file-backed rule database.
func OpenRuleDatabase(path string) (*RuleDatabase, error) {
	db, err := openRuleDatabase(path, false)
	if err != nil {
		return nil, err
	}
	if err := migrateRuleDatabase(db.db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("initialize rule database: %w", err)
	}
	return db, nil
}

func openRuleDatabase(path string, readOnly bool) (*RuleDatabase, error) {
	if path == "" {
		return nil, errors.New("SQLite rule database requires a path")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve rule database path: %w", err)
	}
	slashPath := filepath.ToSlash(absolute)
	if !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	query := url.Values{"_pragma": {"busy_timeout(5000)"}}
	if readOnly {
		query.Set("mode", "ro")
	}

	dsn := url.URL{
		Scheme:   "file",
		Path:     slashPath,
		RawQuery: query.Encode(),
	}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, fmt.Errorf("open rule database: %w", err)
	}
	db.SetMaxOpenConns(1)
	return &RuleDatabase{db: db}, nil
}

func ReadRuleProfiles(path string) ([]managedapps.ChildProfile, error) {
	db, err := openRuleDatabase(path, true)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	return db.Profiles()
}

func migrateRuleDatabase(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := applyMigrationSet(tx, "rules_"); err != nil {
		return err
	}
	return tx.Commit()
}

// Close closes the rule database.
func (db *RuleDatabase) Close() error {
	return db.db.Close()
}

// ImportProfiles stores the initial rule snapshot once.
func (db *RuleDatabase) ImportProfiles(profiles []managedapps.ChildProfile) error {
	if len(profiles) == 0 {
		return errors.New("rule import requires at least one child profile")
	}
	if _, err := managedapps.NewRegistry(profiles); err != nil {
		return fmt.Errorf("validate imported profiles: %w", err)
	}
	data, err := json.Marshal(profiles)
	if err != nil {
		return fmt.Errorf("encode imported profiles: %w", err)
	}

	result, err := db.db.Exec(`
		INSERT INTO rule_snapshot (id, profiles_json)
		VALUES (1, ?)
		ON CONFLICT (id) DO NOTHING
	`, string(data))
	if err != nil {
		return fmt.Errorf("write initial rule snapshot: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check rule import result: %w", err)
	}
	if rows == 0 {
		return errors.New("rule database is already initialized")
	}
	return nil
}

// Profiles reads the stored profiles from the rule database.
func (db *RuleDatabase) Profiles() ([]managedapps.ChildProfile, error) {
	var data string
	err := db.db.QueryRow(`SELECT profiles_json FROM rule_snapshot WHERE id = 1`).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read rule snapshot: %w", err)
	}

	var profiles []managedapps.ChildProfile
	if err := json.Unmarshal([]byte(data), &profiles); err != nil {
		return nil, fmt.Errorf("decode rule snapshot: %w", err)
	}
	return profiles, nil
}

// ErrRuleSnapshotConflict indicates that the stored snapshot no longer matches.
var ErrRuleSnapshotConflict = errors.New("rule snapshot has changed")

// ReplaceProfiles replaces the imported snapshot if it still matches expected.
func (db *RuleDatabase) ReplaceProfiles(expected, replacement []managedapps.ChildProfile) error {
	if len(replacement) == 0 {
		return errors.New("rule replacement requires at least one child profile")
	}
	if _, err := managedapps.NewRegistry(replacement); err != nil {
		return fmt.Errorf("validate replacement profiles: %w", err)
	}

	currentJSON, err := json.Marshal(expected)
	if err != nil {
		return fmt.Errorf("encode expected profiles: %w", err)
	}
	replacementJSON, err := json.Marshal(replacement)
	if err != nil {
		return fmt.Errorf("encode replacement profiles: %w", err)
	}

	result, err := db.db.Exec(`
		UPDATE rule_snapshot
		SET profiles_json = ?
		WHERE id = 1 AND profiles_json = ?
	`, string(replacementJSON), string(currentJSON))
	if err != nil {
		return fmt.Errorf("replace rule snapshot: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check rule replacement result: %w", err)
	}
	if rows == 0 {
		return ErrRuleSnapshotConflict
	}
	return nil
}
