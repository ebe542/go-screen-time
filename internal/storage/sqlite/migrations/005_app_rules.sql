CREATE TABLE IF NOT EXISTS app_rules (
    child_id TEXT NOT NULL,
    app_id TEXT NOT NULL,
    definition TEXT NOT NULL,
    PRIMARY KEY (child_id, app_id)
);