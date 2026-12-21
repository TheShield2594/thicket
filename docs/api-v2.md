# API v2: for apps

`/api/v2` is the versioned API apps use to connect to a self-hosted
Thicket: the iOS app first. It covers chat, memory, people and
approvals. Everything follows the same rules as chat and the web app:
only admins change roles and levels, and changes go in the trail.

`GET /api/v2` tells an app what it's talking to:
`{"name": "thicket", "api": "2.0", "auth": ["password", "link"], "oidc": false}`.

## Signing in

`POST /api/v2/auth/login` with `{"username": "kim", "password": "…", "device": "Kim's iPhone"}`,
or `{"link": "<a one-time sign-in link or its token>", "device": "…"}`, returns
`{"token": "thk_api_…", "token_id": 12, "user": {…}}`. Send it as
`Authorization: Bearer thk_api_…` on every call. Wrong passwords lock a
username for 15 minutes after five tries, as in the web app.

`POST /api/v2/auth/logout` revokes the token. `cli` tokens work here too; an agent's `mcp` token doesn't ([kinds](api.md#tokens)). Admins see and revoke tokens
with `thicket api-token list` / `revoke`.

## Chat

The same threads as the web app: `<user id>.<sprig id>` for a sprig's own
thread, `<user id>.all` for the room where sprigs are named.

| | |
|---|---|
| `GET /api/v2/me` | the user, the sprigs they can talk to |
| `GET /api/v2/chats/{chat}/messages?before=ID` | history, newest 60 |
| `POST /api/v2/chats/{chat}/messages` | `{"text": "…"}`, or a multipart form with `text` and `file` parts (images, PDFs, voice messages) |
| `DELETE /api/v2/chats/{chat}/messages/{id}` | delete |
| `POST /api/v2/chats/{chat}/messages/{id}/pin` | `{"pinned": true}` |
| `GET /api/v2/chats/{chat}/messages/{id}/audio?part=N` | a message's audio, for messages with `"audio": true`: part `N` of `audio_parts` (from 0; the first when left out). A spoken reply comes a sentence or so at a time; play the parts in order |
| `PUT /api/v2/sprigs/{id}/voice` | `{"mode": "brief" \| "full" \| "off"}`: how this sprig speaks to you |
| `GET /api/v2/events` | server-sent events: new messages, typing, deletions, `audio` (part `part` of a spoken reply was added to message `id`; parts come in order) |

A message made of recordings only is something the person said: once
it's transcribed, a `message` event with the same `id` carries the
transcript as its `content` and `"spoken": true`. Replace the copy you
have. The recording itself is kept (as the message's audio) only with the
`voice.keep_audio` setting.

Replies arrive on the event stream (or poll the history). Each sprig in
`/me` has `speaks` (`never`, `when_spoken_to`, `always`) and `voice_mode`
(`brief`, `full`, `off`).

## The weekly digest

The signed-in person's own choice of the [weekly digest](operations.md#the-weekly-digest).
Nobody reads or changes anyone else's.

| | |
|---|---|
| `GET /api/v2/digest` | `{"mode": "always" \| "skip_empty" \| "off", "modes": [...], "day": "sunday" \| … \| "off", "time": "18:00", "timezone": "Europe/London"}`. `day` and `time` are the household's (`digest.day`, `digest.time`), in the person's own timezone; `day` `"off"` means the household has it switched off |
| `PUT /api/v2/digest` | `{"mode": "skip_empty"}`: `always` (a quiet week gets one line), `skip_empty` (a quiet week sends nothing) or `off`. Returns the same as `GET` |

The web app uses the same endpoints under `/api/`.

## Approvals and the trail

| | |
|---|---|
| `GET /api/v2/approvals` | what's waiting for this person's OK (`always_asks` says why one asks whatever the level, if it does) |
| `POST /api/v2/approvals/{id}` | `{"approve": true}` or `false` |
| `GET /api/v2/trail` | permission changes and what Patch did (admins: all) |
| `POST /api/v2/trail/{id}/undo` | undo one |
| `PUT /api/v2/levels` | admins: `{"sprig": "hal", "tool": "mcp_ha__turn_on", "level": "ask"}` (`""` resets) |
| `GET /api/v2/sprigs/{id}/mail/allowlist` | a sprig's mail allowlist, for whoever may read its mail: `{"allowlist": ["shop@vendor.example", "@vendor.example"]}` |
| `PATCH /api/v2/sprigs/{id}/mail/allowlist` | its owner only: `{"add": [...], "remove": [...]}`; in the trail. See [Email](mail.md) |
| `GET /api/v2/sprigs/{id}/browser/allowlist` | the sites a sprig's browser may load, for adults who can see the sprig (a private sprig's: its person): `{"allowlist": ["shop.example"]}` |
| `PATCH /api/v2/sprigs/{id}/browser/allowlist` | its owner only: `{"add": [...], "remove": [...]}` (site names; a pasted address is cut to its host); in the trail. See [The browser](browser.md) |

## Memory

What sprigs remember about the signed-in person, **facts** apart from
**relationship** memory (how things are going with one sprig: `tone`,
`likes`, `dislikes`, `inside_joke`, `shared_history`). Sprigs use a
change from their next reply.

| | |
|---|---|
| `GET /api/v2/memories` | `{"facts": [...], "relationship": [...]}`. `?sprig=juniper` narrows to the shared layer and that sprig's own |
| `POST /api/v2/memories` | `{"sprig": "juniper", "kind": "tone", "content": "Prefers short answers, no emoji."}`. `sprig` `""` is shared with every sprig (facts only); relationship kinds need a sprig. Parents add to a kid sprig's with its id (and `"person": KID_ID` if it has several kids). Locked unless `"locked": false`; `followup` isn't offered |
| `PATCH /api/v2/memories/{id}` | `{"content": "…", "kind": "likes"}`: locks it too unless `"locked": false` |
| `PUT /api/v2/memories/{id}/lock` | `{"locked": true}`: the memory review never changes a locked memory |
| `POST /api/v2/memories/{id}/undo` | undo the newest change made here (an edit, a lock, or adding it); again to go further back. `{"memory": null}` when it undid the add |
| `DELETE /api/v2/memories/{id}` | forget it for good, history and all: not undoable |

Each memory is `{"id", "group": "facts" \| "relationship", "kind",
"content", "scope": "shared" \| "sprig", "sprig", "sprig_name", "person",
"person_name" (when it isn't yours), "locked", "from" (who it came from,
in words: "memory review", "Patch, in chat", "you", a name), "origin",
"due_at", "created_at", "updated_at", "undoable"}`. Someone else's memory
is a 404, as if it didn't exist. The web app uses the same endpoints under `/api/`.

## People

| | |
|---|---|
| `GET /api/v2/household` | members and their roles; sprigs and their tiers. Someone else's solo sprig is listed for admins only as `{"tier": "solo", "private": true, "belongs_to": 3}` |
| `POST /api/v2/household/invites` | admins: `{"name": "Ana", "role": "admin" | "member"}` returns an invite link (7 days) |
| `PATCH /api/v2/household/members/{id}` | admins: `{"role": "member"}` (`admin` or `member`) |

Errors are `{"error": "…"}` with a 4xx status. `/api/v1` (scripts and CI)
is unchanged; see [Local API](api.md).

## Reaching it from a phone

The API is on Thicket's web port. A phone needs to reach it: put Thicket
behind a reverse proxy with HTTPS (and set `THICKET_PUBLIC_URL`), or use a
VPN such as Tailscale. Expose `/api/v2/` only over HTTPS.
