package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/theshield2594/thicket/internal/channel"
	"github.com/theshield2594/thicket/internal/secrets"
	"github.com/theshield2594/thicket/internal/store"
)

// In the web app a voice message gets a reply with an audio player: the
// audio is attached to the reply and served to its owner only.
func TestWebAppSpokenReplies(t *testing.T) {
	a, _, _, ctx := setup(t)
	if err := os.WriteFile(filepath.Join(a.Cfg.CharactersDir, "pip.md"), []byte(pipSpeaks), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.Chars.Load(); err != nil {
		t.Fatal(err)
	}
	if err := a.Secrets.Put(ctx, secrets.OpenRouterKey, "sk-or-test"); err != nil {
		t.Fatal(err)
	}
	speech := &speechServer{}
	speechSrv := httptest.NewServer(speech.handler(t))
	defer speechSrv.Close()
	if err := a.Settings.Set(ctx, "speech_url", speechSrv.URL+"/v1"); err != nil {
		t.Fatal(err)
	}
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	go a.Web.Run(runCtx, a.Engine.HandleIncoming)
	waitFor(t, "web adapter", a.Web.Connected)
	srv := httptest.NewServer(a.Web.Handler())
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	w := &webClient{t: t, base: srv.URL, c: &http.Client{Jar: jar}}
	token, _ := a.DB.CreateWebLink(ctx, 0, time.Hour)
	if code, out := w.do("POST", "/api/login", map[string]string{"token": token}, true); code != 200 {
		t.Fatalf("login: %d %v", code, out)
	}
	owner, _ := a.DB.Owner(ctx)
	chat := fmt.Sprintf("%d.pip", owner.ID)

	if code, out := w.postFiles("/api/chats/"+chat+"/messages", "", upload{"voice message.webm", "audio/webm", "webm bytes"}); code != 200 {
		t.Fatalf("upload: %d %v", code, out)
	}
	var msgs []store.WebMessage
	waitFor(t, "a spoken reply", func() bool {
		msgs, _ = a.DB.WebMessages(ctx, chat, 0, 10)
		return len(msgs) == 2 && msgs[1].Audio
	})
	if msgs[1].Character != "pip" || msgs[1].Content != "Pip here! I'll sort your calendar." {
		t.Fatalf("reply: %+v", msgs[1])
	}
	if reqs := speech.take(); len(reqs) != 1 || reqs[0]["voice"] != "nova" || reqs[0]["response_format"] != "mp3" {
		t.Fatalf("speech: %v", reqs)
	}
	res, err := w.c.Get(srv.URL + "/api/chats/" + chat + "/messages/" + strconv.FormatInt(msgs[1].ID, 10) + "/audio")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || string(body) != "OggS voice=nova" || res.Header.Get("Content-Type") != "audio/ogg" {
		t.Fatalf("audio: %d %q %q", res.StatusCode, body, res.Header.Get("Content-Type"))
	}
	if cc := res.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("personal audio may be cached: %q", cc)
	}

	// A reply deleted while its speech was being made stays deleted; with
	// no reply named, the audio is a message of its own.
	pip := channel.Persona{ID: "pip", Name: "Pip"}
	if ids, err := a.Web.SendVoice(ctx, chat, pip, channel.Voice{Audio: []byte("ID3"), Format: "mp3", Text: "Gone.", With: "999999"}); err != nil || len(ids) != 0 {
		t.Fatalf("voice for a deleted reply: %v %v", ids, err)
	}
	if got, _ := a.DB.WebMessages(ctx, chat, 0, 10); len(got) != 2 {
		t.Fatalf("a deleted reply came back: %+v", got)
	}
	ids, err := a.Web.SendVoice(ctx, chat, pip, channel.Voice{Audio: []byte("ID3"), Format: "mp3", Text: "On its own."})
	if got, _ := a.DB.WebMessages(ctx, chat, 0, 10); err != nil || len(got) != 3 || !got[2].Audio || len(ids) != 1 || ids[0] != strconv.FormatInt(got[2].ID, 10) {
		t.Fatalf("standalone voice: %v %v %+v", ids, err, got)
	}
	// Signed out, or someone else's chat: no audio.
	if res, _ := http.Get(srv.URL + "/api/chats/" + chat + "/messages/" + strconv.FormatInt(msgs[1].ID, 10) + "/audio"); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", res.StatusCode)
	}

	// The brief/full toggle.
	if code, _ := w.do("PUT", "/api/sprigs/pip/voice", map[string]string{"mode": "loud"}, true); code != http.StatusBadRequest {
		t.Fatalf("bad mode: %d", code)
	}
	if code, out := w.do("PUT", "/api/sprigs/pip/voice", map[string]string{"mode": "brief"}, true); code != 200 || out["voice_mode"] != "brief" {
		t.Fatalf("set brief: %d %v", code, out)
	}
	_, me := w.do("GET", "/api/me", nil, false)
	for _, s := range me["sprigs"].([]any) {
		if v := s.(map[string]any); v["id"] == "pip" && (v["voice_mode"] != "brief" || v["speaks"] != "when_spoken_to") {
			t.Fatalf("pip's voice: %v", v)
		}
	}
}

// Push-to-talk: a recording on its own becomes its transcript, marked
// spoken, and the recording itself isn't kept unless voice.keep_audio is
// on. A reply's audio can come in parts, each served on its own.
func TestWebAppPushToTalk(t *testing.T) {
	a, _, _, ctx := setup(t)
	if err := os.WriteFile(filepath.Join(a.Cfg.CharactersDir, "pip.md"), []byte(pipSpeaks), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.Chars.Load(); err != nil {
		t.Fatal(err)
	}
	if err := a.Secrets.Put(ctx, secrets.OpenRouterKey, "sk-or-test"); err != nil {
		t.Fatal(err)
	}
	speechSrv := httptest.NewServer((&speechServer{}).handler(t))
	defer speechSrv.Close()
	if err := a.Settings.Set(ctx, "speech_url", speechSrv.URL+"/v1"); err != nil {
		t.Fatal(err)
	}
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	go a.Web.Run(runCtx, a.Engine.HandleIncoming)
	waitFor(t, "web adapter", a.Web.Connected)
	srv := httptest.NewServer(a.Web.Handler())
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	w := &webClient{t: t, base: srv.URL, c: &http.Client{Jar: jar}}
	token, _ := a.DB.CreateWebLink(ctx, 0, time.Hour)
	if code, out := w.do("POST", "/api/login", map[string]string{"token": token}, true); code != 200 {
		t.Fatalf("login: %d %v", code, out)
	}
	owner, _ := a.DB.Owner(ctx)
	chat := fmt.Sprintf("%d.pip", owner.ID)
	audioOf := func(id int64, part string) (int, string) {
		t.Helper()
		res, err := w.c.Get(srv.URL + "/api/chats/" + chat + "/messages/" + strconv.FormatInt(id, 10) + "/audio" + part)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}
	talk := func() []store.WebMessage {
		t.Helper()
		before, _ := a.DB.WebMessages(ctx, chat, 0, 100)
		if code, out := w.postFiles("/api/chats/"+chat+"/messages", "", upload{"voice message.webm", "audio/webm", "webm bytes"}); code != 200 {
			t.Fatalf("talk: %d %v", code, out)
		}
		var msgs []store.WebMessage
		waitFor(t, "a spoken reply", func() bool {
			msgs, _ = a.DB.WebMessages(ctx, chat, 0, 100)
			return len(msgs) == len(before)+2 && msgs[len(msgs)-1].Audio
		})
		return msgs[len(before):]
	}

	// Default: the words are kept, the recording isn't.
	got := talk()
	said, reply := got[0], got[1]
	if !said.Spoken || said.Role != "user" || !strings.HasPrefix(said.Content, "Remind me to call Maya at five.") {
		t.Fatalf("the transcript should replace the recording: %+v", said)
	}
	if said.Audio {
		t.Fatalf("a recording was kept by default: %+v", said)
	}
	var kept int
	a.DB.DB().QueryRow("SELECT COUNT(*) FROM web_audio WHERE message_id = ?", said.ID).Scan(&kept)
	if kept != 0 {
		t.Fatalf("%d recordings stored by default", kept)
	}
	if code, _ := audioOf(said.ID, ""); code != http.StatusNotFound {
		t.Fatalf("recording served: %d", code)
	}
	if reply.Spoken || reply.AudioParts != 1 {
		t.Fatalf("reply: %+v", reply)
	}

	// A second part of the reply's audio is served on its own; the first
	// is still the default.
	pip := channel.Persona{ID: "pip", Name: "Pip"}
	if _, err := a.Web.SendVoice(ctx, chat, pip, channel.Voice{Audio: []byte("ID3 two"), Format: "mp3", Text: "More.", With: strconv.FormatInt(reply.ID, 10), Part: 1}); err != nil {
		t.Fatal(err)
	}
	if m, _ := a.DB.WebMessageByID(ctx, chat, reply.ID); m.AudioParts != 2 {
		t.Fatalf("parts: %+v", m)
	}
	if code, body := audioOf(reply.ID, "?part=1"); code != 200 || body != "ID3 two" {
		t.Fatalf("part 1: %d %q", code, body)
	}
	if code, body := audioOf(reply.ID, ""); code != 200 || body != "OggS voice=nova" {
		t.Fatalf("part 0: %d %q", code, body)
	}
	if code, _ := audioOf(reply.ID, "?part=-1"); code != http.StatusBadRequest {
		t.Fatalf("bad part: %d", code)
	}

	// voice.keep_audio keeps the recording with the message, for its
	// owner, until retention removes the message.
	if err := a.Settings.Set(ctx, "voice.keep_audio", "true"); err != nil {
		t.Fatal(err)
	}
	said = talk()[0]
	if !said.Spoken || !said.Audio {
		t.Fatalf("kept recording: %+v", said)
	}
	if code, body := audioOf(said.ID, ""); code != 200 || body != "webm bytes" {
		t.Fatalf("kept recording served: %d %q", code, body)
	}
	// More than one recording: all kept, in order, as its parts.
	send := func(files ...upload) store.WebMessage {
		t.Helper()
		before, _ := a.DB.WebMessages(ctx, chat, 0, 100)
		if code, out := w.postFiles("/api/chats/"+chat+"/messages", "", files...); code != 200 {
			t.Fatalf("post: %d %v", code, out)
		}
		var msgs []store.WebMessage
		waitFor(t, "a spoken reply", func() bool {
			msgs, _ = a.DB.WebMessages(ctx, chat, 0, 100)
			return len(msgs) == len(before)+2 && msgs[len(msgs)-1].Audio
		})
		return msgs[len(before)]
	}
	said = send(upload{"one.webm", "audio/webm", "first take"}, upload{"two.ogg", "audio/ogg", "second take"})
	if !said.Spoken || said.AudioParts != 2 {
		t.Fatalf("two recordings: %+v", said)
	}
	if code, body := audioOf(said.ID, "?part=1"); code != 200 || body != "second take" {
		t.Fatalf("second recording: %d %q", code, body)
	}
	// One not heard (the model refuses FLAC): the message keeps its file
	// names, so the person sees which, and nothing is kept.
	said = send(upload{"one.webm", "audio/webm", "heard"}, upload{"song.flac", "audio/flac", "not heard"})
	if said.Spoken || said.Audio || !strings.Contains(said.Content, "song.flac") || !strings.Contains(said.Content, "one.webm") {
		t.Fatalf("partly heard: %+v", said)
	}

	if err := a.DB.PruneWeb(ctx, -time.Hour); err != nil {
		t.Fatal(err)
	}
	a.DB.DB().QueryRow("SELECT COUNT(*) FROM web_audio").Scan(&kept)
	if kept != 0 {
		t.Fatalf("%d audio parts outlived message retention", kept)
	}

	// Typed text with a recording stays as typed.
	if code, out := w.postFiles("/api/chats/"+chat+"/messages", "listen to this", upload{"clip.webm", "audio/webm", "webm bytes"}); code != 200 {
		t.Fatalf("text and audio: %d %v", code, out)
	}
	var msgs []store.WebMessage
	waitFor(t, "a reply", func() bool {
		msgs, _ = a.DB.WebMessages(ctx, chat, 0, 100)
		return len(msgs) == 2
	})
	if msgs[0].Spoken || !strings.HasPrefix(msgs[0].Content, "listen to this") {
		t.Fatalf("typed message changed: %+v", msgs[0])
	}
}
