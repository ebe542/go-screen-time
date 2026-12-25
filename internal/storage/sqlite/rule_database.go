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

// ReadBrokerSettings loads the stored broker settings from an existing database.
func ReadBrokerSettings(path string) (BrokerSettings, error) {
	db, err := openRuleDatabase(path, true)
	if err != nil {
		return BrokerSettings{}, err
	}
	defer db.Close()
	return db.BrokerSettings()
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

// Initialize stores the initial profiles and both services' settings in one transaction.
func (db *RuleDatabase) Initialize(
	profiles []managedapps.ChildProfile,
	settings BrokerSettings,
	observation ObservationSettings,
) error {
	if len(profiles) == 0 {
		return errors.New("rule initialization requires at least one child profile")
	}
	if _, err := managedapps.NewRegistry(profiles); err != nil {
		return fmt.Errorf("validate initial profiles: %w", err)
	}

	profilesJSON, err := json.Marshal(profiles)
	if err != nil {
		return fmt.Errorf("encode initial profiles: %w", err)
	}
	settingsJSON, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("encode initial broker settings: %w", err)
	}
	observationJSON, err := json.Marshal(observation)
	if err != nil {
		return fmt.Errorf("encode initial observation settings: %w", err)
	}

	tx, err := db.db.Begin()
	if err != nil {
		return fmt.Errorf("begin rule initialization: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`
		INSERT INTO rule_snapshot (id, profiles_json)
		VALUES (1, ?)
	`, string(profilesJSON)); err != nil {
		return fmt.Errorf("insert initial rule snapshot: %w", err)
	}
	if _, err := tx.Exec(`
		INSERT INTO broker_settings (id, settings_json)
		VALUES (1, ?)
	`, string(settingsJSON)); err != nil {
		return fmt.Errorf("insert initial broker settings: %w", err)
	}
	if _, err := tx.Exec(`
		INSERT INTO observation_settings (id, settings_json)
		VALUES (1, ?)
	`, string(observationJSON)); err != nil {
		return fmt.Errorf("insert initial observation settings: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit rule initialization: %w", err)
	}
	return nil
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

// BrokerSettings holds the machine settings used by the launch policy broker.
type BrokerSettings struct {
	ExeEnforcementMode     string   `json:"exe_enforcement_mode"`
	Baseline               []string `json:"baseline"`
	CloseHelperPath        string   `json:"close_helper_path"`
	RestartObservationPipe string   `json:"restart_observation_pipe"`
}

// ObservationSettings holds the optional parent access and offline bonus settings.
type ObservationSettings struct {
	Parents *ParentSettings `json:"parents,omitempty"`
	Bonus   *BonusSettings  `json:"bonus,omitempty"`
}

// ParentSettings configures authentication for the parent interface.
type ParentSettings struct {
	AllowedSIDs      []string `json:"allowed_sids"`
	PasswordVerifier string   `json:"password_verifier"`
}

// BonusSettings identifies the PC and the protected key files used for offline bonus messages.
type BonusSettings struct {
	PCID                  string   `json:"pc_id"`
	PCPrivateKeyFile      string   `json:"pc_private_key_file"`
	TrustedParentKeyFiles []string `json:"trusted_parent_key_files"`
}

// SaveObservationSettings stores the observation settings separately from the child profiles.
func (db *RuleDatabase) SaveObservationSettings(settings ObservationSettings) error {
	data, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("encode observation settings: %w", err)
	}

	_, err = db.db.Exec(`
		INSERT INTO observation_settings (id, settings_json)
		VALUES (1, ?)
		ON CONFLICT (id) DO UPDATE SET settings_json = excluded.settings_json
	`, string(data))
	if err != nil {
		return fmt.Errorf("save observation settings: %w", err)
	}
	return nil
}

// ObservationSettings loads the stored settings for the observation service.
func (db *RuleDatabase) ObservationSettings() (ObservationSettings, error) {
	var data string
	err := db.db.QueryRow("SELECT settings_json FROM observation_settings WHERE id = 1").Scan(&data)
	if err != nil {
		return ObservationSettings{}, fmt.Errorf("read observation settings: %w", err)
	}

	var settings ObservationSettings
	if err := json.Unmarshal([]byte(data), &settings); err != nil {
		return ObservationSettings{}, fmt.Errorf("decode observation settings: %w", err)
	}
	return settings, nil
}

// SaveBrokerSettings stores the broker settings without changing child profiles.
func (db *RuleDatabase) SaveBrokerSettings(settings BrokerSettings) error {
	data, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("encode broker settings: %w", err)
	}

	_, err = db.db.Exec(`
		INSERT INTO broker_settings (id, settings_json)
		VALUES (1, ?)
		ON CONFLICT (id) DO UPDATE SET settings_json = excluded.settings_json
	`, string(data))
	if err != nil {
		return fmt.Errorf("save broker settings: %w", err)
	}
	return nil
}

// BrokerSettings loads the stored broker settings.
func (db *RuleDatabase) BrokerSettings() (BrokerSettings, error) {
	var data string
	err := db.db.QueryRow("SELECT settings_json FROM broker_settings WHERE id = 1").Scan(&data)
	if err != nil {
		return BrokerSettings{}, fmt.Errorf("read broker settings: %w", err)
	}

	var settings BrokerSettings
	if err := json.Unmarshal([]byte(data), &settings); err != nil {
		return BrokerSettings{}, fmt.Errorf("decode broker settings: %w", err)
	}
	return settings, nil
}
