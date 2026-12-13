-- Read-only token for dashboard widgets (GET /api/widget). One row at most; only the hash is stored.
CREATE TABLE widget_token (
    id           INTEGER PRIMARY KEY CHECK (id = 1),
    token_hash   TEXT NOT NULL,
    created_at   INTEGER NOT NULL,
    last_used_at INTEGER
);
