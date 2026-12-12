# Local API and CLI

Scripts on the machine running Thicket can message a sprig and get its
reply, list sprigs and jobs, and run a job now. Use it for a build that
should report its result, a cron script, a shell alias, or another tool's
integration.

## Tokens

Every call needs a token. Make one from the command line:

```bash
docker compose exec thicket thicket api-token create laptop
```

The token (`thk_api_…`) is printed once; only a hash is stored. It acts as
the owner unless you pass `--user discord:ID` or `--user telegram:ID`, and
can do what that person can do in chat: the same sprigs, memories,
approvals and spend caps.

```bash
thicket api-token list
thicket api-token revoke 3
```

Each token has a kind, which the server enforces:

| Kind | Made by | Reaches |
|---|---|---|
| `cli` (the default) | `thicket api-token create NAME` | `/api/v1` and `/api/v2`, everything its person can do |
| `mcp` | `thicket api-token create NAME --kind mcp` | `/api/v1` only: messages, sprigs, jobs, stop. It can't answer approvals (whatever the request says), pause, resume or undo, and what it asks a sprig to change is held in its person's inbox. For [`thicket mcp`](mcp-server.md). |
| `app` | signing in to an app (`POST /api/v2/auth/login`) | `/api/v2` only. Ends when its person changes their password. |

Tokens made before kinds existed are `cli`, or `app` if an app made them.

## From the command line

The `ask`, `jobs` and `run-job` commands talk to the running Thicket, so
they need the token in `THICKET_API_TOKEN` (or a file named by
`THICKET_API_TOKEN_FILE`):

```bash
export THICKET_API_TOKEN=thk_api_…
thicket ask "what's on my calendar tomorrow?"
thicket ask --sprig pip --conversation planning "move the dentist to Friday"
make test 2>&1 | tail -50 | thicket ask --sprig juniper -   # message on stdin
thicket jobs
thicket run-job 4 --payload "deploy finished: v2.3.1"
```

Inside the container these work as they are, against
`http://127.0.0.1:8080`. To run them from the host, use the same binary
(or `docker compose exec -e THICKET_API_TOKEN thicket thicket ask …`), and
set `THICKET_API_URL` if Thicket isn't at `http://127.0.0.1:8080`.

## HTTP

All endpoints take `Authorization: Bearer thk_api_…` and speak JSON.

### `POST /api/v1/messages`

```json
{"text": "what did the CI say?", "sprig": "pip", "conversation": "ci"}
```

`sprig` (id or name) and `conversation` are optional. `"no_approvals":
true` marks the message as coming from an agent acting for you: it can't
answer an approval prompt (the [MCP server](mcp-server.md) always sets it). Without `sprig`,
whoever you spoke to last in that conversation answers, as in chat.
Conversations (up to 40 lowercase letters, digits, `-` or `_`; default
`default`) are separate threads, per token, kept apart from your chat
apps. Memories are shared, as everywhere.

The response comes when the sprigs are done, which can take a while with
tools (up to 3 minutes):

```json
{"conversation": "ci", "replies": [{"sprig_id": "pip", "sprig": "Pip", "text": "…"}]}
```

`replies` can hold several messages: a handoff adds the next sprig's, and
a risky action adds an approval prompt. Answer that with another message
in the same conversation, `{"text": "approve", "conversation": "ci"}`.

A message is handled exactly like a DM: anything that looks like a key or
password is refused, not stored. `429` means more than 20 messages in a
minute.

### `POST /api/v1/stop`

`{"conversation": "ci"}` (optional; default `default`) stops the reply in
progress there, without waiting for it: the stopped request then returns
the sprig's "Okay, stopped." With no reply running, it stops your running
jobs. Answers `{"stopped_reply": true, "stopped_jobs": []}`. From the
command line: `thicket stop [--conversation NAME]`. Pressing Ctrl-C during
`thicket ask` also stops the reply.

### `POST /api/v1/pause`, `POST /api/v1/resume`, `GET /api/v1/pause`

The kill switch. An empty body pauses (or resumes) everything, which only
the owner may do; `{"sprig": "pip"}` pauses one sprig, which its owner may
do (the person a private sprig belongs to, or the owner or an admin for a
shared one). Each answers with the pauses in force, like the `GET`:
`{"pauses": [{"scope": "*", "name": "everything", "reason": "through the API", "paused_at": "…"}]}`.
Refused requests get `403` and are recorded in the trail. See
[Pausing](operations.md#pausing-the-kill-switch).

### `POST /api/v1/trail/{id}/undo`

Undoes one [trail](operations.md#the-trail) entry as the token's user, by
the same rules as the dashboard and "undo" in chat: `{"result": "Undone: …"}`,
or `400` with why not. Command line: `thicket trail` lists the trail (from
the database, so it works while Thicket is down) and
`thicket trail undo ID` calls this.

### `GET /api/v1/sprigs`

`{"sprigs": [{"id": "juniper", "name": "Patch", "role": "…", "host": true}]}`

### `GET /api/v1/jobs`

The token's jobs: `id`, `name`, `kind` (`cron` or `webhook`), `schedule`,
`sprig`, `enabled` and the status of the `last_run`. Also `tasks`: the ten
most recent background tasks (`delegate_task`), each with `id`, `sprig`
(who did it), `from` (who gave it), `task`, `status` (`running`, `ok`,
`empty`, `error`, `stopped` or `interrupted`), `error`, `started_at` and
`finished_at`. `thicket jobs` lists them after the jobs.

### `POST /api/v1/jobs/{id}/run`

Runs a job now, scheduled or webhook, optionally with input:
`{"payload": "…"}` (up to 64 KB; it reaches the sprig marked as outside
data). Returns `202`; the sprig messages you on your chat app with the
result, and the run is in the job history. As with webhooks: `409` if
paused, `429` within a minute of the last run or after 50 runs in a day.

## Reaching it

The API is served on port 8080 with `/health`. The compose file publishes
that port on `127.0.0.1` only, so only the host and the container can call
it. If you put a reverse proxy in front of Thicket (for the web app or
webhooks), don't expose `/api/v1/` unless you mean to: the token is then
all that protects it. The rest of `/api/` belongs to the web app and does
need to be reachable for it.
