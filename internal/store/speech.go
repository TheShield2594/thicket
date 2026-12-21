package store

import (
	"context"
	"database/sql"
	"errors"
)

// Speech modes: how a sprig answers someone out loud.
const (
	SpeechBrief = "brief" // a short spoken summary; the full text alongside
	SpeechFull  = "full"  // the whole reply read aloud (the default)
	SpeechOff   = "off"   // never out loud, whatever the sprig's file says
)

// SpeechMode is how a person likes a sprig to speak to them (SpeechFull
// if they never said).
func (s *Store) SpeechMode(ctx context.Context, userID int64, character string) (string, error) {
	var mode string
	err := s.db.QueryRowContext(ctx, "SELECT mode FROM speech_prefs WHERE user_id = ? AND character = ?", userID, character).Scan(&mode)
	if errors.Is(err, sql.ErrNoRows) {
		return SpeechFull, nil
	}
	return mode, err
}

// SetSpeechMode stores how a person likes a sprig to speak to them.
func (s *Store) SetSpeechMode(ctx context.Context, userID int64, character, mode string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO speech_prefs (user_id, character, mode, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (user_id, character) DO UPDATE SET mode = excluded.mode, updated_at = excluded.updated_at`,
		userID, character, mode, s.unix())
	return err
}

// AddWebAudio stores part of the spoken audio of a web message. Parts
// play in order; a message with one has part 0 only.
func (s *Store) AddWebAudio(ctx context.Context, messageID int64, part int, contentType string, data []byte) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO web_audio (message_id, part, content_type, data) VALUES (?, ?, ?, ?)
		ON CONFLICT (message_id, part) DO UPDATE SET content_type = excluded.content_type, data = excluded.data`, messageID, part, contentType, data)
	return err
}

// WebAudio returns one part of the spoken audio of a message in a web
// chat.
func (s *Store) WebAudio(ctx context.Context, chatID string, messageID int64, part int) (data []byte, contentType string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT a.data, a.content_type FROM web_audio a JOIN web_messages w ON w.id = a.message_id
		WHERE w.chat_id = ? AND a.message_id = ? AND a.part = ?`, chatID, messageID, part).Scan(&data, &contentType)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	return data, contentType, err
}
