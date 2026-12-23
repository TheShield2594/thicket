-- The homelab's history: what broke and when it was over, numbers worth a
-- trend, how things are set up, and what changed.
CREATE TABLE lab_incidents (
    id            INTEGER PRIMARY KEY,
    key           TEXT NOT NULL,              -- the issue's id, from the homelab plugin
    source        TEXT NOT NULL DEFAULT '',
    severity      TEXT NOT NULL DEFAULT '',
    summary       TEXT NOT NULL DEFAULT '',
    caused_by     TEXT NOT NULL DEFAULT '',   -- the key of the issue that explains it
    opened_at     INTEGER NOT NULL,
    last_seen_at  INTEGER NOT NULL,
    missing_since INTEGER,                    -- not seen since, but not called over yet
    clear_polls   INTEGER NOT NULL DEFAULT 0,
    cleared_at    INTEGER,
    flaps         INTEGER NOT NULL DEFAULT 0, -- came back soon after it cleared
    notified      INTEGER NOT NULL DEFAULT 0  -- someone was told about it
);
CREATE INDEX lab_incidents_key ON lab_incidents (key, id);
CREATE INDEX lab_incidents_opened ON lab_incidents (opened_at);

CREATE TABLE lab_notes (
    id          INTEGER PRIMARY KEY,
    incident_id INTEGER NOT NULL REFERENCES lab_incidents (id) ON DELETE CASCADE,
    at          INTEGER NOT NULL,
    kind        TEXT NOT NULL, -- action | report
    text        TEXT NOT NULL
);
CREATE INDEX lab_notes_incident ON lab_notes (incident_id);

CREATE TABLE lab_samples (
    id     INTEGER PRIMARY KEY,
    metric TEXT NOT NULL,
    at     INTEGER NOT NULL,
    kind   TEXT NOT NULL,
    label  TEXT NOT NULL,
    used   REAL NOT NULL,
    total  REAL NOT NULL
);
CREATE INDEX lab_samples_metric ON lab_samples (metric, at);
CREATE INDEX lab_samples_at ON lab_samples (at);

CREATE TABLE lab_items (
    key     TEXT PRIMARY KEY,
    scope   TEXT NOT NULL,
    name    TEXT NOT NULL,
    attrs   TEXT NOT NULL,
    missing INTEGER NOT NULL DEFAULT 0 -- reads in a row it wasn't there
);

-- Scopes read in full at least once: from then on, a new item is news.
CREATE TABLE lab_scopes (
    scope TEXT PRIMARY KEY
);

CREATE TABLE lab_changes (
    id      INTEGER PRIMARY KEY,
    at      INTEGER NOT NULL,
    key     TEXT NOT NULL,
    kind    TEXT NOT NULL, -- added | removed | changed | job
    summary TEXT NOT NULL,
    detail  TEXT NOT NULL DEFAULT '',
    ref     TEXT UNIQUE    -- a job's id, so it's recorded once
);
CREATE INDEX lab_changes_at ON lab_changes (at);
