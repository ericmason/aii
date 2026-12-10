package store

const schema = `
CREATE TABLE IF NOT EXISTS sessions (
    id              INTEGER PRIMARY KEY,
    agent           TEXT NOT NULL,
    session_uid     TEXT NOT NULL,
    workspace       TEXT,
    title           TEXT,
    summary         TEXT,
    started_at      INTEGER,
    ended_at        INTEGER,
    source_path     TEXT NOT NULL,
    source_mtime_ns INTEGER NOT NULL DEFAULT 0,
    source_size     INTEGER NOT NULL DEFAULT 0,
    UNIQUE(agent, session_uid)
);

CREATE TABLE IF NOT EXISTS messages (
    id            INTEGER PRIMARY KEY,
    session_id    INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    ordinal       INTEGER NOT NULL,
    role          TEXT NOT NULL,
    ts            INTEGER,
    content       TEXT NOT NULL,
    source_offset INTEGER,
    UNIQUE(session_id, ordinal)
);

CREATE VIRTUAL TABLE IF NOT EXISTS messages_fts USING fts5(
    content,
    role UNINDEXED,
    content='messages',
    content_rowid='id',
    tokenize='porter unicode61 remove_diacritics 2'
);

-- Secondary FTS tuned for code identifiers (CamelCase, snake_case, digits).
-- Trigram tokenizer matches any 3+ char substring, so "UserID" is found by
-- "userid" — which porter/unicode61 splits on case boundaries and misses.
CREATE VIRTUAL TABLE IF NOT EXISTS messages_fts_tri USING fts5(
    content,
    content='messages',
    content_rowid='id',
    tokenize='trigram case_sensitive 0'
);

CREATE TRIGGER IF NOT EXISTS messages_ai AFTER INSERT ON messages BEGIN
    INSERT INTO messages_fts(rowid, content, role) VALUES (new.id, new.content, new.role);
    INSERT INTO messages_fts_tri(rowid, content) VALUES (new.id, new.content);
END;
CREATE TRIGGER IF NOT EXISTS messages_ad AFTER DELETE ON messages BEGIN
    INSERT INTO messages_fts(messages_fts, rowid, content, role) VALUES ('delete', old.id, old.content, old.role);
    INSERT INTO messages_fts_tri(messages_fts_tri, rowid, content) VALUES ('delete', old.id, old.content);
END;
CREATE TRIGGER IF NOT EXISTS messages_au AFTER UPDATE ON messages BEGIN
    INSERT INTO messages_fts(messages_fts, rowid, content, role) VALUES ('delete', old.id, old.content, old.role);
    INSERT INTO messages_fts(rowid, content, role) VALUES (new.id, new.content, new.role);
    INSERT INTO messages_fts_tri(messages_fts_tri, rowid, content) VALUES ('delete', old.id, old.content);
    INSERT INTO messages_fts_tri(rowid, content) VALUES (new.id, new.content);
END;

-- needs_reindex marks a file whose batch never reached the database.
-- Its mtime and size still describe the file, so the usual "unchanged
-- since last run" check would skip it; sources reparse a marked file
-- from the start instead.
CREATE TABLE IF NOT EXISTS index_state (
    source_path   TEXT PRIMARY KEY,
    mtime_ns      INTEGER NOT NULL,
    size          INTEGER NOT NULL,
    last_offset   INTEGER NOT NULL DEFAULT 0,
    fingerprint   TEXT,
    needs_reindex INTEGER NOT NULL DEFAULT 0
);

-- Cloud-sync bookkeeping. Keyed by the portable natural key — not the
-- local rowid — so epoch/chain memory survives DeleteBySourcePath: a
-- truncated-and-reindexed session recomputes a mismatched chain
-- against its cached prefix and correctly bumps its epoch.
CREATE TABLE IF NOT EXISTS sync_state (
    agent       TEXT NOT NULL,
    session_uid TEXT NOT NULL,
    epoch       INTEGER NOT NULL DEFAULT 1,
    chain_count INTEGER NOT NULL DEFAULT 0,
    chain_hash  BLOB    NOT NULL DEFAULT x'',
    excluded    INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (agent, session_uid)
);

CREATE TABLE IF NOT EXISTS sync_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

-- One row per model API request (or, for agents that log running totals,
-- one row per running-total snapshot; see cumulative). Rows are keyed by
-- agent and session_uid rather than sessions.id, so they outlive the session
-- row: a re-index that deletes and re-inserts a session, or a transcript
-- that the agent deletes, leaves recorded usage in place.
CREATE TABLE IF NOT EXISTS token_usage (
    id                    INTEGER PRIMARY KEY,
    agent                 TEXT NOT NULL,
    session_uid           TEXT NOT NULL,
    request_key           TEXT NOT NULL,
    ts                    INTEGER,
    model                 TEXT,
    input_tokens          INTEGER NOT NULL DEFAULT 0,
    output_tokens         INTEGER NOT NULL DEFAULT 0,
    cache_creation_tokens INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens     INTEGER NOT NULL DEFAULT 0,
    cumulative            INTEGER NOT NULL DEFAULT 0,
    seq                   INTEGER,
    UNIQUE(agent, request_key)
);

CREATE INDEX IF NOT EXISTS idx_token_usage_session ON token_usage(agent, session_uid);
CREATE INDEX IF NOT EXISTS idx_token_usage_ts      ON token_usage(ts);

CREATE INDEX IF NOT EXISTS idx_sessions_agent     ON sessions(agent);
CREATE INDEX IF NOT EXISTS idx_sessions_workspace ON sessions(workspace);
CREATE INDEX IF NOT EXISTS idx_sessions_started   ON sessions(started_at);
CREATE INDEX IF NOT EXISTS idx_sessions_uid       ON sessions(session_uid);
CREATE INDEX IF NOT EXISTS idx_sessions_uid_lower ON sessions(lower(session_uid));
CREATE INDEX IF NOT EXISTS idx_messages_session   ON messages(session_id, ordinal);
`

// searchIndexName is a covering index for search: it maps an FTS hit's
// rowid to its session and metadata without reading the message row,
// whose large content spreads rows across many pages. Search names it
// with INDEXED BY because the planner otherwise prefers the rowid lookup.
const searchIndexName = "idx_messages_id_session"

// searchIndexSQL is kept out of schema: building it on a large existing
// database takes minutes and holds the write lock, so Open attempts it
// separately and tolerates another process holding the lock.
const searchIndexSQL = `CREATE INDEX IF NOT EXISTS ` + searchIndexName + ` ON messages(id, session_id, ordinal, role, ts)`
