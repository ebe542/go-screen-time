CREATE TABLE IF NOT EXISTS rule_snapshot (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    profiles_json TEXT NOT NULL
);
