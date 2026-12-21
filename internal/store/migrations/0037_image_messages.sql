-- Messages gain an 'image' role: the name of an image the user sent, kept
-- (with its bytes on disk) so later turns of the conversation can re-send
-- it for follow-up questions, the way document text is kept.
-- SQLite can't change a CHECK constraint in place, so the table is rebuilt.
CREATE TABLE messages_new (
    id              INTEGER PRIMARY KEY,
    conversation_id INTEGER NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    role            TEXT    NOT NULL CHECK (role IN ('user', 'assistant', 'event', 'document', 'image')),
    character       TEXT    NOT NULL DEFAULT '',
    content         TEXT    NOT NULL,
    created_at      INTEGER NOT NULL,
    pinned          INTEGER NOT NULL DEFAULT 0
);
INSERT INTO messages_new (id, conversation_id, role, character, content, created_at, pinned)
    SELECT id, conversation_id, role, character, content, created_at, pinned FROM messages;
DROP TABLE messages;
ALTER TABLE messages_new RENAME TO messages;
CREATE INDEX messages_conv ON messages (conversation_id, id);
