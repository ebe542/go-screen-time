CREATE TABLE IF NOT EXISTS app_limit_overrides (
    child_id TEXT NOT NULL,
    app_id TEXT NOT NULL,
    limit_ns INTEGER NOT NULL CHECK (limit_ns >= 0),
    PRIMARY KEY (child_id, app_id)
);