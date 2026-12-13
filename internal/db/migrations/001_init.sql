-- newsfeed schema v1. Times are Unix seconds (UTC).

CREATE TABLE settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE sections (
    id       INTEGER PRIMARY KEY,
    name     TEXT NOT NULL UNIQUE,
    position INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE sources (
    id                 INTEGER PRIMARY KEY,
    name               TEXT NOT NULL,
    kind               TEXT NOT NULL,                 -- adapter: rss | hn | lobsters | apod
    url                TEXT NOT NULL DEFAULT '',
    section_id         INTEGER REFERENCES sections(id) ON DELETE SET NULL,
    mode               TEXT NOT NULL DEFAULT 'followed' CHECK (mode IN ('followed', 'ranked')),
    weight             REAL NOT NULL DEFAULT 1,
    max_per_edition    INTEGER NOT NULL DEFAULT 0,    -- 0 = no per-source cap
    min_score          REAL NOT NULL DEFAULT 0,       -- scored sources only (HN points, Lobsters score)
    fetch_interval_min INTEGER NOT NULL DEFAULT 60,
    max_age_hours      INTEGER NOT NULL DEFAULT 48,   -- older items are never candidates
    title_include      TEXT NOT NULL DEFAULT '',      -- pattern; empty = everything
    title_exclude      TEXT NOT NULL DEFAULT '',      -- pattern; empty = nothing
    require_match      INTEGER NOT NULL DEFAULT 0,    -- 1 = only items matching a boost rule
    options            TEXT NOT NULL DEFAULT '{}',    -- adapter-specific JSON
    enabled            INTEGER NOT NULL DEFAULT 1,
    next_fetch_at      INTEGER NOT NULL DEFAULT 0,
    last_fetch_at      INTEGER,
    last_ok_at         INTEGER,
    last_new_at        INTEGER,
    last_error         TEXT NOT NULL DEFAULT '',
    created_at         INTEGER NOT NULL
);

CREATE TABLE items (
    id             INTEGER PRIMARY KEY,
    source_id      INTEGER NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    external_id    TEXT NOT NULL,
    canonical_url  TEXT NOT NULL,
    url            TEXT NOT NULL,
    discussion_url TEXT NOT NULL DEFAULT '',
    title          TEXT NOT NULL,
    summary        TEXT NOT NULL DEFAULT '',
    image_url      TEXT NOT NULL DEFAULT '',
    author         TEXT NOT NULL DEFAULT '',
    published_at   INTEGER NOT NULL,
    first_seen_at  INTEGER NOT NULL,
    score          REAL,
    comments       INTEGER,
    dup_of         INTEGER REFERENCES items(id) ON DELETE SET NULL,
    consumed_at    INTEGER,                         -- placed in an edition (shown or cut); never a candidate again
    opened_at      INTEGER,
    dismissed_at   INTEGER,
    feedback       INTEGER,                         -- reserved: +1 / -1 thumbs (phase 4)
    UNIQUE (source_id, external_id)
);
CREATE INDEX items_canonical ON items(canonical_url);
CREATE INDEX items_first_seen ON items(first_seen_at);
CREATE INDEX items_candidates ON items(consumed_at, dup_of);

CREATE TABLE editions (
    id           INTEGER PRIMARY KEY,
    slot_key     TEXT NOT NULL UNIQUE,              -- e.g. 2026-12-13T08:00
    kind         TEXT NOT NULL DEFAULT 'regular',   -- regular | bestof (phase 3)
    scheduled_at INTEGER NOT NULL,
    built_at     INTEGER NOT NULL
);

CREATE TABLE edition_items (
    edition_id INTEGER NOT NULL REFERENCES editions(id) ON DELETE CASCADE,
    item_id    INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    status     TEXT NOT NULL CHECK (status IN ('shown', 'cut')),
    position   INTEGER NOT NULL,
    rank_score REAL NOT NULL,
    reason     TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (edition_id, item_id)
);
CREATE INDEX edition_items_item ON edition_items(item_id);

CREATE TABLE rules (
    id        INTEGER PRIMARY KEY,
    source_id INTEGER REFERENCES sources(id) ON DELETE CASCADE,   -- NULL = all sources
    kind      TEXT NOT NULL CHECK (kind IN ('boost', 'mute')),
    pattern   TEXT NOT NULL,                       -- substring, or /regex/
    weight    REAL NOT NULL DEFAULT 0.5            -- boost only
);

-- Long-lived per-item facts for stats; outlive the 7-day item purge.
CREATE TABLE facts (
    id          INTEGER PRIMARY KEY,
    item_id     INTEGER REFERENCES items(id) ON DELETE SET NULL,
    source_id   INTEGER,
    source_name TEXT NOT NULL,
    edition_at  INTEGER NOT NULL,
    status      TEXT NOT NULL,
    rank_score  REAL NOT NULL,
    opened      INTEGER NOT NULL DEFAULT 0,
    dismissed   INTEGER NOT NULL DEFAULT 0,
    saved       INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX facts_item ON facts(item_id);
CREATE INDEX facts_edition_at ON facts(edition_at);

-- Auth (single owner).
CREATE TABLE credentials (
    id           INTEGER PRIMARY KEY,
    cred_id      BLOB NOT NULL UNIQUE,
    data         TEXT NOT NULL,                     -- JSON webauthn.Credential
    name         TEXT NOT NULL,
    created_at   INTEGER NOT NULL,
    last_used_at INTEGER
);

CREATE TABLE sessions (
    token_hash   TEXT PRIMARY KEY,
    created_at   INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL,
    user_agent   TEXT NOT NULL DEFAULT '',
    method       TEXT NOT NULL DEFAULT 'passkey'
);

CREATE TABLE recovery_codes (
    code_hash TEXT PRIMARY KEY,
    used_at   INTEGER
);

CREATE TABLE enroll_tokens (
    token_hash TEXT PRIMARY KEY,
    expires_at INTEGER NOT NULL
);
