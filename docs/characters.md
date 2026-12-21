# Character file reference

Each sprig is one Markdown file in the characters directory
(`/data/characters` in Docker), named after its id: `pip.md` has `id: pip`.
The file starts with YAML frontmatter between `---` lines. Everything after
the second `---` is free-form background that goes into the sprig's prompt
as-is: backstory, appearance, example lines.

You rarely need to write one by hand: ask Patch to bring someone on and they
writes it for you. But you can always edit the files, and **your edits
win**: Thicket remembers the hash of every file it writes, and if you've
changed one by hand it never overwrites it. It saves its version as
`<id>.proposed.md` next to yours instead, and tells you.

Changes are picked up within about 10 seconds, no restart needed. If a file
has a problem, it's skipped and the host sprig tells you exactly what's
wrong.

## Example

```markdown
---
id: pip
name: Pip
role: Keeps the calendar and makes sure nothing sneaks up on you.
avatar: pip.png
color: "#e0a458"
personality:
  traits:
    - punctual
    - upbeat
    - a bit of a worrier
  quirks:
    - counts down to everything
  catchphrases:
    - "Tick tock!"
voice:
  style:
    - Brisk, cheerful, short sentences.
    - Always gives times in the user's timezone.
  never_say:
    - "I'm just a bot"
relationships:
  user: Their trusty timekeeper. Proud when they're early.
  characters:
    juniper: Looks up to Patch, who brought Pip on.
tools:
  - schedule
  - mcp:calendar/*
initiative:
  check_ins: false
  follow_ups: true
  quiet_hours: "22:00-08:00"
  daily_messages: 3
---

Pip is a small, round sprig with a pocket watch for a belly...
```

## Fields

| Field | Required | Meaning |
|---|---|---|
| `id` | yes | 2-32 lowercase letters, digits, dashes. Must match the file name. |
| `name` | yes | Full name. |
| `nickname` | | What they go by in chat (a full name like Bartholomew → Bart). Users can address either. |
| `role` | yes | One sentence: who they are and what they're for. |
| `host` | | `true` for exactly one sprig: the one that greets new users, runs onboarding and reports problems. By default that's Patch, the homelab bot (file `juniper.md`: the host's id is still `juniper`, so older installs keep their memories). |
| `avatar` | | An `https://` image URL, or a file name in the characters folder (served at `/avatars/` when `THICKET_PUBLIC_URL` is set). |
| `color` | | Hex colour for the side bar of DM messages, e.g. `"#5aa469"`. |
| `personality.traits` | yes | 1-6 core traits; 3-4 works best. |
| `personality.quirks` | | Habits and oddities. |
| `personality.catchphrases` | | Used sparingly, not in every message. |
| `voice.style` | yes | Rules for how they talk. |
| `voice.never_say` | | Phrases they never say. Checked in code before every reply; a reply that uses one is rewritten. |
| `voice.speaks` | | When they answer out loud: `never`, `when_spoken_to` (the default: a voice message gets a voice message back) or `always`. See [Speaking out loud](#speaking-out-loud). |
| `voice.sounds_like` | | The speech voice they speak in, as the speech server names it (`nova`, `af_heart`). Empty: the `speech_voice` setting. |
| `relationships.user` | | How they see you. |
| `relationships.characters` | | How they see other sprigs, keyed by id. |
| `tools` | | Tool scopes, below. |
| `initiative.check_ins` | | May send a gentle check-in after you've been quiet for a few days (`checkin_days`, default 3). At most one per quiet spell, across all sprigs. |
| `initiative.follow_ups` | | Follows up on things you mentioned ("how did the interview go?"). |
| `initiative.quiet_hours` | | `"22:00-08:00"` in your timezone: no proactive messages then. Job and trigger results that finish during quiet hours are held and delivered when they end. |
| `initiative.daily_messages` | | How many messages the sprig may start itself (job and trigger results, check-ins, follow-ups) per person per day, in that person's timezone: 1-50, default 3. Once it's used up, results wait for the next day. Replies never count. Ask the sprig ("message me at most 5 times a day") to change it, or its quiet hours, in chat. |
| `initiative.morning_brief` | | A time like `"07:30"` (each person's timezone): a short brief of anything due today. Off when left out. See [Briefs and reminders](#briefs-and-reminders). |
| `initiative.due_reminders` | | `true`: a reminder when something noted as due ("the bill is due Friday") is coming up. |
| `actions.quiet` | | `true` keeps routine built-in work (scheduling jobs, making webhooks and triggers) to the trail, without a line in the chat. What it does through integrations is always said, with undo where there is one. See [Saying what was done](mcp.md#saying-what-was-done-and-undo). |
| `model` | | Override the chat model for this sprig (an OpenRouter model id). |
| `created_by` | | Informational. |
| `belongs_to` | | A Thicket user id (`thicket user list`): the sprig is that person's own, and only they can talk to it, see it in the web app or its dashboard card, or hand work to it. Leave it off (the default) for a sprig everyone shares. The host is always shared. Ask Patch for a "private" sprig and they set it to you. |

Unknown fields are an error, so typos don't silently do nothing.

### Speaking out loud

Send a sprig a voice message (a Telegram voice note, a Discord audio
file, or the web app's recorder) and, by default, it answers with one:
the text reply first, then the same reply read aloud in its voice.
Telegram gets a voice note, Discord an audio attachment, and the web app
a player under the reply, which plays on its own after push-to-talk (see
[Talking in the web app](voice.md#talking-in-the-web-app)). `voice.speaks: always` has it answer out loud
every time; `never` keeps it to text. Scheduled jobs, check-ins and
notices are never spoken.

```yaml
voice:
  style:
    - Brisk, cheerful, short sentences.
  speaks: when_spoken_to
  sounds_like: nova
```

Each person chooses how each sprig talks back to them: **full** reads the
whole reply (the default), **brief** says a short version and sends the
full text alongside, **off** is text only. Say "voice brief", "voice
full" or "voice off" to the sprig (or "voice" to hear how it's set), or
use the Voice buttons in its details in the web app. Code, links and
formatting aren't read out, and very long replies are cut at about 4,000
characters with "the rest is in the message".

Speech is made by an OpenAI-compatible speech endpoint
(`POST /v1/audio/speech`): the [voice plugin](voice.md) (Piper) when it's
running and `local_voice` is on, otherwise the model server (`model_url`,
OpenRouter), or a local speech server such as Kokoro-FastAPI beside
Ollama, set with `speech_url`. `speech_model` and `speech_voice` choose
the model and the default voice. Spoken replies count against the spend
caps like any model call: OpenRouter speech is priced at
`speech_usd_per_1k_chars` (default $0.015 per 1,000 characters), and a
local speech server is free. If speech fails, the text has already gone
out, and admins are told once a day.

Kid sprigs speak only once a parent allows it (`allow: [voice]`, or the
Voice box on the web app's kid screen).

### Quiet hours and the daily budget

Quiet hours and `daily_messages` apply to every message a sprig starts
itself. A held result is delivered when quiet hours end, or with the next
day's budget, with a note saying when it was written; one still held after
a day goes to **Needs you** on the dashboard instead, and the trail says
so. Check-ins and follow-ups simply wait for their next chance. Some
things always get through at once and don't count: replies to you,
requests for your approval, safety alerts to parents, and failures that
need you. If one arrives during your quiet hours (or past the day's
limit), it says why. The web app's sprig details and the dashboard show
how much of today's budget is used and what's held.

### Briefs and reminders

A sprig can speak first, without a scheduled job:

- **Morning brief** (`initiative.morning_brief: "07:30"`): at that time in
  your timezone, anything due today, in a few lines.
- **Due reminders** (`initiative.due_reminders: true`): when something a
  sprig noted with a due time (a follow-up: "the water bill is due Friday
  at 5") is coming up, within the next three hours. Once per item. A
  sprig only mentions its own follow-ups and shared ones.

Switch them on in the file or in chat ("Pip, send me a morning brief at
7:30"; Patch offers them when they
sets up a new sprig). What to say is gathered by Thicket; the sprig writes
it in its own voice, and it goes the way every unprompted message goes:
quiet hours and the daily budget (a brief whose time falls in quiet hours
comes when they end, up to two hours late, else that day's is skipped),
the checks below, and the app you want to be reached on. A family sprig
briefs everyone who uses Thicket; a private sprig its person. Kid sprigs
never do any of this.

### Nothing new, nothing sent

A sprig with nothing new to say stays quiet. Every message it starts
itself (job and trigger results, check-ins, follow-ups) is checked once
it's written, before it's sent or held:

- **A rerun is dropped.** If it says what one of the sprig's last three
  messages to you said (nearly the same words and exactly the same
  times, dates and numbers, in the same order), it isn't sent. Messages
  held for quiet hours are checked again just before they go out, so two
  held results that say the same thing arrive once.
- **Nothing new, nothing sent.** If nothing changed since the sprig last
  wrote to you (nothing on your calendar for the next day and nothing
  newly put on it, no follow-ups due, nothing new waiting for you, no new
  memories, no other job results) and the message brings nothing of its
  own (a due follow-up, a trigger's new items, something a job looked up
  online or in an integration), it isn't sent. A morning briefing on an
  empty day sends nothing; you never get "nothing new today". A routine
  that stands alone (it calls no tools and fires on no event, like a
  word of the day or a short poem) brings its own news, so it skips this
  rule and goes to the cheap model.
- **Otherwise the cheap model takes a look** (`cheap_model`) and drops
  filler. If that check can't run, the message goes out.

The first two are decided by Thicket itself, without a model. A job run
held back is recorded as "nothing to report" with the message it would
have sent; a held-back check-in or follow-up counts as done. The activity
log says what was held back and why.

## Tool scopes

Every sprig can always use its memory (remember, list, forget, follow-ups)
and work with other sprigs (hand off, ask one a question, or give one a background task). Anything else must be granted:

| Scope | Gives |
|---|---|
| `schedule` | Create, list, pause and delete scheduled jobs. |
| `web` | Search the web and read pages ([details](web.md)). |
| `characters` | Interview, preview and create new sprigs. |
| `admin` | Settings, spend report, activity log, integrations, approvals, inviting users, memory rollback. Only usable when the person talking is the owner or an admin. |
| `mcp:<integration>/*` | Every tool of an integration. |
| `mcp:<integration>/<tool>` | One tool of an integration. |

`admin` and `characters` can only be granted by editing the file; in chat,
Patch can grant `schedule`, `web` and integration scopes.

What a granted tool may do is set separately, per sprig and tool, with
permission levels (`read`, `draft`, `ask`, `act`): see
[Approvals and permission levels](mcp.md#approvals-and-permission-levels).

## A sprig's folder

Next to `<id>.md`, a sprig can have a folder:

```
characters/
  pip.md
  pip/
    avatar.json        its drawn look
    voice_tests/       reference exchanges for thicket voice-check
    skills/            skills only this sprig is offered, one <id>.md each
```

Sprigs Patch brings on get the first two, written only after you approve
them. `skills/` holds the sprig's own skills, taught in chat or written
by hand: the folder is the source of truth, and Thicket picks up a new,
changed or removed file by itself. See
[A sprig's own skills](skills.md#a-sprigs-own-skills).

## Avatars

Each sprig is drawn from parts, no image generation involved:

| Part | Choices |
|---|---|
| `body` | round, tall, pear, bean |
| `color` | any `#rrggbb` (defaults to the character's color) |
| `hat` | sprout, curl, clover, fern, none |
| `hat_color` | any `#rrggbb` |
| `accessory` | none, watering-can, glasses, scarf, book, lantern |
| `expression` | happy, calm, curious, sleepy, determined |

They live in `<id>/avatar.json`; anything missing is picked from the
sprig's id, so every sprig has a look. The avatar animates for idle,
thinking, working, sleeping and stuck, on the dashboard and at
`/avatars/<id>.svg`.

It also shows how the sprig's last reply went, read by the personality
check (`consistency_check`) in the same cheap-model call, so it costs
nothing extra. **Pleased** (arched eyes, a wide smile, a little heart)
follows a reply that landed in character; **unsure** (a raised brow, a
wobbly mouth, a question mark) follows one rewritten for drifting out of
character, a refusal or hedge, or an approval the sprig is waiting on.
Either face replaces the `expression` for the moment, and fades back
after five minutes (an approval's unsure lasts until it's answered, up to
the same five minutes). With the check off, replies count as pleased
unless they used a banned phrase.

Discord and Telegram use the `avatar` image field, since they can't show
SVG. Discord shows a mood when there's a picture for it next to the
avatar: with `avatar: pip.png`, `pip.pleased.png` and `pip.unsure.png`
are used while the mood lasts (served at `/avatars/` like the avatar, so
`THICKET_PUBLIC_URL` must be set). Telegram has no per-message pictures,
so it can't show moods.

## Voice tests

A sprig can have reference exchanges in `<id>/voice_tests/*.yaml` next to
its file. `thicket voice-check <id>` replays them and flags drift: see
[Running Thicket](operations.md#thicket-voice-check-sprig).

## Memory

A sprig's memory is not in its file. It lives in the database, scoped:

- **Shared**: things every sprig may know about you (your name, family,
  preferences).
- **Personal**: just between you and that sprig (in-jokes, shared history,
  their tasks).

Each user's memories are separate. Exporting a character never includes
memories.
