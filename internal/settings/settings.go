// Package settings resolves runtime settings: a value set in chat (stored in
// the database) wins over the environment default.
package settings

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/theshield2594/thicket/internal/config"
	"github.com/theshield2594/thicket/internal/store"
)

type Key struct {
	Name string
	Help string
	Kind string // string | float | bool | int
}

// Known lists the settings users may change in chat. Anything else is refused.
var Known = []Key{
	{"model", "primary chat model (a model id on the server model_url points at)", "string"},
	{"fallback_model", "model used when the primary fails", "string"},
	{"cheap_model", "small model for memory review and personality checks", "string"},
	{"budget.daily_usd", "daily spend cap in USD (0 = no cap)", "float"},
	{"budget.monthly_usd", "monthly spend cap in USD (0 = no cap)", "float"},
	{"budget.ask_above_usd", "before something that would cost more than this (a long PDF read with OCR, a background task, a long conversation on a big model), the sprig says the estimate and asks first (0 = never ask)", "float"},
	{"consistency_check", "run the personality check on replies (true/false)", "bool"},
	{"checkin_days", "days of quiet before a sprig checks in (0 = never)", "int"},
	{"history_tokens", "how much of the conversation each reply includes, in tokens (0 = automatic: 12000 on OpenRouter, 3000 on a local model); older parts are summarised", "int"},
	{"model_url", "where models run: OpenRouter's API, a hosted provider's OpenAI-compatible API (OpenCode Zen or Go, Nous Portal, OpenAI, Anthropic, Gemini, Groq, DeepSeek and others; see docs/providers.md), or a local server such as http://192.168.1.20:11434/v1 (Ollama)", "url"},
	{"model_usd_per_mtok_in", "for spend caps on a pay-as-you-go provider that doesn't report costs (not OpenRouter, not a subscription): dollars per million prompt tokens (0 = count as free)", "float"},
	{"model_usd_per_mtok_out", "the same, per million reply tokens", "float"},
	{"web_search", "how sprigs with the web scope search: auto, openrouter (OpenRouter's web search, about $0.02 a search), searxng (your own SearXNG at search_url), or off", "choice"},
	{"search_url", "address of your SearXNG instance, e.g. http://192.168.1.20:8888", "url"},
	{"document_chars", "how much of a PDF's text is kept for follow-up questions, in characters (0 = none, at most 100000); it's re-sent with every later reply in the conversation", "int"},
	{"transcribe_model", "model that transcribes voice messages; it must accept audio (OpenRouter model id). With transcribe_url set, the model name sent there if you changed it (else whisper-1)", "string"},
	{"transcribe_url", "where voice messages are transcribed: empty = the voice plugin when it's running and local_voice is on, else OpenRouter with transcribe_model; or a local OpenAI-compatible speech-to-text server such as http://192.168.1.20:7071/v1 (whisper.cpp)", "url"},
	{"local_voice", "use the voice plugin (docker compose --profile voice: whisper.cpp and Piper) for voice messages and spoken replies while it's running and transcribe_url or speech_url is empty (true/false; on for new installs, off for ones upgraded from before it existed)", "bool"},
	{"timezone", "the household's timezone, which new people start with (IANA name such as Europe/London; each person can have their own)", "timezone"},
	{"backup_dir", "folder that scheduled full backups are written to, e.g. /backups (empty = off; in Docker it must be a mounted folder)", "path"},
	{"backup_schedule", "when scheduled backups run, as a cron line in the server's timezone (default 0 3 * * * = 03:00 every day)", "cron"},
	{"backup_keep", "how many scheduled backups to keep (the oldest are removed)", "int"},
	{"pdf_engine", "how PDFs are read: auto, native, cloudflare-ai (free, text only) or mistral-ocr (scans, $2 per 1,000 pages)", "choice"},
	{"limits.tool_calls_per_minute", "most tool calls one sprig makes in a minute (0 = no limit); limits.sprig.<id>.tool_calls_per_minute sets one sprig's", "int"},
	{"limits.actions_per_hour", "most actions one sprig takes in an hour without asking (tools that change something, at act level; 0 = no limit); limits.sprig.<id>.actions_per_hour sets one sprig's", "int"},
	{"limits.integration_calls_per_minute", "most calls to one integration in a minute, from all sprigs together (0 = no limit); limits.integration.<name>.calls_per_minute sets one integration's", "int"},
	{"speech_url", "where spoken replies are made: empty = the voice plugin when it's running and local_voice is on, else the model server (model_url); or a local OpenAI-compatible speech server such as http://192.168.1.20:8880/v1 (Kokoro)", "url"},
	{"speech_model", "model that reads replies aloud (an OpenRouter speech model id, or the local speech server's model, e.g. kokoro)", "string"},
	{"speech_voice", "voice sprigs speak in when their character file names none (e.g. alloy, or af_heart on Kokoro)", "string"},
	{"voice.keep_audio", "keep the recordings people send from the web app (push-to-talk and voice messages) with their message, until message retention removes it (true/false; off = a recording is dropped once it's transcribed, and only the words are kept)", "bool"},
	{"speech_usd_per_1k_chars", "what OpenRouter speech costs per 1,000 characters read aloud, for the spend caps (a local speech server costs nothing)", "float"},
	{"homelab.autofix", "let the bot fix common problems on its own and tell you after: start or restart a container, VM or TrueNAS app that should be running (at most 3 times an hour each); anything else still asks (true/false)", "bool"},
	{"homelab.critical_anytime", "send alerts about critical homelab problems (a host, pool or site that's down) right away, even in quiet hours or past the day's message limit; warnings always wait (true/false)", "bool"},
	{"homelab.heartbeat_url", "an address to call every 5 minutes while the homelab is being watched, such as a Healthchecks.io check or an Uptime Kuma push monitor: that service then tells you when Thicket itself goes quiet (empty = off)", "url"},
	{"digest.day", "the day the host sends each adult the weekly digest (what each sprig did, what needs them, what it cost), in their own timezone: sunday to saturday, or off", "choice"},
	{"digest.time", "the time of day the weekly digest goes out, in each adult's own timezone, as HH:MM (24-hour)", "clock"},
}

// Clock reads a time of day, HH:MM in 24-hour time.
func Clock(s string) (hour, minute int, err error) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		return 0, 0, err
	}
	return t.Hour(), t.Minute(), nil
}

// cronParser reads backup_schedule the way job schedules are read.
var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// BackupSchedule parses a backup_schedule value.
func BackupSchedule(spec string) (cron.Schedule, error) { return cronParser.Parse(spec) }

// intMax caps "int" settings that have an upper limit.
var intMax = map[string]int{"document_chars": 100000, "backup_keep": 365}

// choices lists the allowed values of "choice" settings.
var choices = map[string][]string{
	"pdf_engine": {"auto", "native", "cloudflare-ai", "mistral-ocr"},
	"web_search": {"auto", "openrouter", "searxng", "off"},
	"digest.day": {"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "off"},
}

func lookup(name string) (Key, bool) {
	if id, period, ok := SprigCapKey(name); ok && id != "" {
		return Key{name, "per-sprig " + period + " cap", "float"}, true
	}
	if strings.HasPrefix(name, "limits.sprig.") && (strings.HasSuffix(name, ".tool_calls_per_minute") || strings.HasSuffix(name, ".actions_per_hour")) ||
		strings.HasPrefix(name, "limits.integration.") && strings.HasSuffix(name, ".calls_per_minute") {
		return Key{name, "rate limit override (0 = no limit)", "int"}, true
	}
	for _, k := range Known {
		if k.Name == name {
			return k, true
		}
	}
	return Key{}, false
}

type Settings struct {
	db  *store.Store
	cfg *config.Config
	// CharacterExists validates per-character budget keys. Set by the app.
	CharacterExists func(id string) bool
}

func New(db *store.Store, cfg *config.Config) *Settings { return &Settings{db: db, cfg: cfg} }

func (s *Settings) defaults() map[string]string {
	return map[string]string{
		"model":                               s.cfg.Model,
		"fallback_model":                      s.cfg.FallbackModel,
		"cheap_model":                         s.cfg.CheapModel,
		"budget.daily_usd":                    strconv.FormatFloat(s.cfg.DailyBudgetUSD, 'f', -1, 64),
		"budget.monthly_usd":                  strconv.FormatFloat(s.cfg.MonthlyBudgetUSD, 'f', -1, 64),
		"budget.ask_above_usd":                "0.25",
		"consistency_check":                   "true",
		"homelab.autofix":                     "true",
		"homelab.critical_anytime":            "true",
		"checkin_days":                        "3",
		"limits.tool_calls_per_minute":        "30",
		"limits.actions_per_hour":             "20",
		"limits.integration_calls_per_minute": "60",
		"pdf_engine":                          "auto",
		"transcribe_model":                    config.DefaultFallbackModel,
		"transcribe_url":                      "",
		"local_voice":                         "true",
		"voice.keep_audio":                    "false",
		"web_search":                          "auto",
		"search_url":                          s.cfg.SearchURL,
		"history_tokens":                      "0",
		"document_chars":                      "20000",
		"model_url":                           s.cfg.ModelURL,
		"timezone":                            "",
		"backup_dir":                          "",
		"backup_schedule":                     "0 3 * * *",
		"backup_keep":                         "7",
		"speech_url":                          "",
		"speech_model":                        "openai/gpt-4o-mini-tts",
		"speech_voice":                        "alloy",
		// gpt-4o-mini-tts is about $0.015 a minute, ~1,000 characters.
		"speech_usd_per_1k_chars": "0.015",
		"digest.day":              "sunday",
		"digest.time":             "18:00",
	}
}

func (s *Settings) String(ctx context.Context, name string) string {
	if v, ok, err := s.db.Setting(ctx, name); err == nil && ok {
		return v
	}
	return s.defaults()[name]
}

// Default is the value a setting has until someone changes it.
func (s *Settings) Default(name string) string { return s.defaults()[name] }

// Choices lists the allowed values of a "choice" setting.
func Choices(name string) []string { return choices[name] }

// IsSet reports whether a setting was changed in chat (not a default).
func (s *Settings) IsSet(ctx context.Context, name string) bool {
	_, ok, err := s.db.Setting(ctx, name)
	return err == nil && ok
}

func (s *Settings) Float(ctx context.Context, name string) float64 {
	f, _ := strconv.ParseFloat(s.String(ctx, name), 64)
	return f
}

func (s *Settings) Int(ctx context.Context, name string) int {
	n, _ := strconv.Atoi(s.String(ctx, name))
	return n
}

func (s *Settings) Bool(ctx context.Context, name string) bool {
	b, _ := strconv.ParseBool(s.String(ctx, name))
	return b
}

// Set validates and stores a setting. An empty value resets to the default.
func (s *Settings) Set(ctx context.Context, name, value string) error {
	k, ok := lookup(name)
	if !ok {
		return fmt.Errorf("unknown setting %q", name)
	}
	if id, period, ok := SprigCapKey(name); ok {
		// The cap is read back by character id, so only a real id works.
		id = strings.ToLower(id)
		if s.CharacterExists == nil || !s.CharacterExists(id) {
			return fmt.Errorf("no sprig with id %q; use the character id (e.g. juniper), not the nickname", id)
		}
		name = SprigCap(id, period)
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return s.db.DeleteSetting(ctx, name)
	}
	switch k.Kind {
	case "float":
		f, err := strconv.ParseFloat(strings.TrimPrefix(value, "$"), 64)
		if err != nil || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
			return fmt.Errorf("%s needs a non-negative number", name)
		}
		value = strconv.FormatFloat(f, 'f', -1, 64)
	case "int":
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 {
			return fmt.Errorf("%s needs a non-negative whole number", name)
		}
		if name == "backup_keep" && n < 1 {
			return fmt.Errorf("%s must be at least 1", name)
		}
		if lim, ok := intMax[name]; ok && n > lim {
			return fmt.Errorf("%s can be at most %d", name, lim)
		}
	case "bool":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("%s needs true or false", name)
		}
		value = strconv.FormatBool(b)
	case "url":
		u, err := url.Parse(value)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || strings.ContainsAny(value, " \n\t") {
			return fmt.Errorf("%s needs an http(s) address like http://192.168.1.20:11434/v1", name)
		}
		value = strings.TrimRight(value, "/")
	case "timezone":
		if _, err := time.LoadLocation(value); err != nil || value == "Local" {
			return fmt.Errorf("%s needs an IANA timezone name such as Europe/London or America/Chicago", name)
		}
	case "path":
		if !filepath.IsAbs(value) || len(value) > 500 || strings.ContainsAny(value, "\n\t\x00") {
			return fmt.Errorf("%s needs a full folder path such as /backups", name)
		}
		value = filepath.Clean(value)
	case "cron":
		if _, err := cronParser.Parse(value); err != nil {
			return fmt.Errorf("%s needs a cron line such as \"0 3 * * *\" (minute hour day month weekday): %v", name, err)
		}
	case "clock":
		if _, _, err := Clock(value); err != nil {
			return fmt.Errorf("%s needs a time of day such as 18:00", name)
		}
		h, m, _ := Clock(value)
		value = fmt.Sprintf("%02d:%02d", h, m)
	case "choice":
		value = strings.ToLower(value)
		if !slices.Contains(choices[name], value) {
			return fmt.Errorf("%s must be one of: %s", name, strings.Join(choices[name], ", "))
		}
	case "string":
		if len(value) > 120 || strings.ContainsAny(value, " \n\t") {
			return fmt.Errorf("%s doesn't look like a model id", name)
		}
	}
	return s.db.SetSetting(ctx, name, value)
}

// SprigCapKey splits budget.character.<id>.daily_usd or .monthly_usd into
// the sprig's id and "daily" or "monthly".
func SprigCapKey(name string) (id, period string, ok bool) {
	rest, found := strings.CutPrefix(name, "budget.character.")
	if !found {
		return "", "", false
	}
	for _, p := range []string{"daily", "monthly"} {
		if id, found := strings.CutSuffix(rest, "."+p+"_usd"); found {
			return id, p, true
		}
	}
	return "", "", false
}

// SprigCap is the setting that holds one sprig's daily or monthly cap.
func SprigCap(id, period string) string { return "budget.character." + id + "." + period + "_usd" }

// Describe returns all current settings as readable lines.
func (s *Settings) Describe(ctx context.Context) []string {
	var out []string
	for _, k := range Known {
		out = append(out, fmt.Sprintf("%s = %s  (%s)", k.Name, s.String(ctx, k.Name), k.Help))
	}
	sort.Strings(out)
	return out
}
