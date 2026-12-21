-- Push-to-talk in the web app (docs/voice.md).

-- spoken: the message was said, not typed. Its content is the
-- transcript; the recording itself is kept only with voice.keep_audio.
ALTER TABLE web_messages ADD COLUMN spoken INTEGER NOT NULL DEFAULT 0;

-- A message's audio comes in parts, played in order: a spoken reply is
-- made a sentence or so at a time, so it starts playing sooner. Audio
-- stored before this is part 0.
CREATE TABLE web_audio_parts (
    message_id   INTEGER NOT NULL REFERENCES web_messages (id) ON DELETE CASCADE,
    part         INTEGER NOT NULL DEFAULT 0 CHECK (part >= 0),
    content_type TEXT    NOT NULL,
    data         BLOB    NOT NULL,
    PRIMARY KEY (message_id, part)
);
INSERT INTO web_audio_parts (message_id, part, content_type, data)
    SELECT message_id, 0, content_type, data FROM web_audio;
DROP TABLE web_audio;
ALTER TABLE web_audio_parts RENAME TO web_audio;
