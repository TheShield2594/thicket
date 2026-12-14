# The homelab bot

Thicket is one bot that looks after your homelab with you. Its name is
**Patch**. Patch watches your Docker hosts (directly or through
Portainer), your Proxmox VE cluster and your TrueNAS server. When something goes wrong, Patch digs into it before
telling you: the container's logs and exit code, the failed backup task's
message, the pool's last scrub. Patch then tells you what broke, why they
think it broke, and what they'd do about it. When everything is quiet,
they suggest one improvement at a time.

Patch remembers your lab: the hardware, what runs where, what matters
most, and every incident with its fix, so you never explain your setup
twice. When something that should be running is down, Patch brings it
back on its own (a restart, a start, a redeploy), checks that it stayed
up, and messages you on Discord with what broke and what they did.
Anything bigger asks you first, and anything destructive is written out
as steps for you to run.

The watching is done by the **homelab plugin** (`thicket-homelab`), a
small container in the default stack. You tell it what to watch in its
environment. Its keys stay in that container, so Thicket and the model
never see them.

## What Patch can see and do

| Tool | What it does | Asks first? |
|---|---|---|
| `homelab_overview` | Everything at a glance: hosts, nodes, storage, pools, current issues | no |
| `homelab_issues` | What's wrong right now, as a list (see below) | no |
| `docker_containers` | Containers on each host: state, health, compose project | no |
| `docker_inspect` | One container's exit code, OOM kill, restart count, health-check output, mounts, ports. Never its environment variables. | no |
| `docker_logs` | The last lines it logged, filtered by text or time | no |
| `docker_container_recover` | start or restart a container that's down or unhealthy | no ([on its own](#fixing-things-on-its-own)) |
| `docker_container_action` | start, stop or restart a container | **yes** |
| `proxmox_nodes`, `proxmox_guests`, `proxmox_storage` | Nodes, VMs and LXCs, and storage, with usage | no |
| `proxmox_failed_tasks` | Backups, replication and migrations that failed recently | no |
| `proxmox_guest_recover` | start a VM or container that's stopped | no ([on its own](#fixing-things-on-its-own)) |
| `proxmox_guest_action` | start, shutdown, reboot or stop a VM or container | **yes** |
| `truenas_pools`, `truenas_alerts` | ZFS pool health, how full, last scrub; TrueNAS's own alerts | no |
| `truenas_apps` | Apps, their state and whether an upgrade is out | no |
| `truenas_app_recover` | start or redeploy an app that's stopped or crashed | no ([on its own](#fixing-things-on-its-own)) |
| `truenas_app_action` | start, stop or redeploy an app | **yes** |
| `portainer_environments`, `portainer_stacks` | Portainer's environments and stacks | no |
| `portainer_stack_file` | A stack's compose file, with passwords, tokens and keys hidden | no |
| `portainer_stack_action` | start, stop or redeploy (pulling images) a stack | **yes** |

Portainer's Docker environments also show up as Docker hosts, so the
`docker_*` tools work on them too.

Only the tools for what you've set up are offered. `HOMELAB_READ_ONLY=true`
removes every tool that changes anything, recovery tools included.

### What counts as an issue

`homelab_issues` reports each of these:

- a container that keeps restarting, is dead, stopped with a non-zero
  exit code (137 is called out as a likely out-of-memory kill), or is
  failing its health check;
- a Proxmox node that isn't online, storage that isn't available, a VM
  or container that's stopped but set to start at boot, an LXC root disk
  filling up, a task that failed in the last 24 hours;
- a ZFS pool that isn't `ONLINE` and healthy, a scrub that found
  errors, TrueNAS alerts at warning level or above, and a TrueNAS app
  that crashed;
- storage or a pool at `HOMELAB_STORAGE_WARN_PERCENT` (default 85%)
  as a warning, 95% as critical;
- any host the plugin can't reach.

Each issue has a stable id, so a trigger fires once when a problem
starts, not on every check. A one-off container that exited with code 0
isn't an issue. To leave a container out entirely, give it the label
`homelab.ignore=true`.

## Setting it up

Edit the `homelab` service in `docker-compose.yml` (or put the variables
in a `.env` file beside it), then `docker compose up -d`. Everything is
optional: set up what you have.

### Docker hosts

```yaml
HOMELAB_DOCKER_HOSTS: "nas=tcp://192.168.1.10:2375, pi=tcp://192.168.1.20:2375"
```

Each entry is `name=address`. The address can be `tcp://` or `http(s)://`
for a Docker API on the network, or `unix:///var/run/docker.sock` for a
socket mounted into the plugin's container.

Use a [docker-socket-proxy](https://github.com/Tecnativa/docker-socket-proxy)
on each host rather than exposing the Docker socket itself. It only
allows the API calls you switch on:

| Proxy setting | Needed for |
|---|---|
| `CONTAINERS=1` | listing, inspecting and reading logs |
| `INFO=1` | host details in the overview (optional) |
| `POST=1` | start, stop and restart (leave it off for read-only) |

For the machine Thicket runs on, uncomment the `dockerproxy` service in
`docker-compose.yml` and use `local=tcp://dockerproxy:2375`. On other
hosts, run the same proxy with its port published on your LAN only.

### Proxmox VE

```yaml
HOMELAB_PROXMOX_URL: https://192.168.1.5:8006
HOMELAB_PROXMOX_TOKEN: thicket@pve!patch=xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx
HOMELAB_PROXMOX_FINGERPRINT: "AB:CD:...:EF"
```

One node's address covers the whole cluster.

1. Create a user for the bot (Datacenter → Permissions → Users, e.g.
   `thicket@pve`).
2. Create an API token for it (API Tokens → Add, e.g. `patch`), and keep
   **Privilege Separation** on.
3. Give the **token** the `PVEAuditor` role on `/` (Permissions → Add →
   API Token Permission). That role is read-only. To let Patch start and
   stop guests, also give it `PVEVMUser` on `/vms`.
4. The token is `user@realm!tokenid=secret`.

Proxmox's certificate is usually self-signed. Pin its SHA-256 fingerprint
(node → System → Certificates → `pve-ssl.pem`, "Fingerprint") in
`HOMELAB_PROXMOX_FINGERPRINT`, or set `HOMELAB_PROXMOX_INSECURE=true` to
skip the check. The pin is safer.

### TrueNAS SCALE

```yaml
HOMELAB_TRUENAS_URL: https://192.168.1.10
HOMELAB_TRUENAS_API_KEY: 1-xxxxxxxxxxxxxxxx
```

This needs TrueNAS 25.04 or later. The plugin uses its JSON-RPC API over
a WebSocket (`/api/current`), which replaces the REST API that TrueNAS
removed. Create the key under your user menu → API Keys. Patch reads
pools, alerts, apps and system info, and can start or redeploy apps. Self-signed
certificates work the same way as with Proxmox:
`HOMELAB_TRUENAS_FINGERPRINT` or `HOMELAB_TRUENAS_INSECURE`.

### Portainer

```yaml
HOMELAB_PORTAINER_URL: https://192.168.1.10:9443
HOMELAB_PORTAINER_API_KEY: ptr_xxxxxxxxxxxxxxxx
```

Create the key under your user menu → My account → Access tokens. Every
Docker environment Portainer manages becomes a Docker host for Patch,
named after the environment, so you don't need a socket proxy on each
host. The key acts as that user: give the user access to the
environments you want watched. Self-signed certificates:
`HOMELAB_PORTAINER_FINGERPRINT` or `HOMELAB_PORTAINER_INSECURE`.

Change Portainer stacks through Portainer (`portainer_stack_action`),
not `docker compose` on the host, or Portainer loses track of them.

### Keys in files

Any key can come from a file instead of the variable, for Docker secrets:
`HOMELAB_PROXMOX_TOKEN_FILE`, `HOMELAB_TRUENAS_API_KEY_FILE`,
`HOMELAB_PORTAINER_API_KEY_FILE`.

### Checking it

`docker compose exec thicket thicket doctor` has a `plugin.homelab` line
showing whether it answers and how many tools it offers. Or ask Patch
"how's the lab?", and they'll run `homelab_overview` and tell you what
they see, including any setup problems.

## Fixing things on its own

Patch brings back what fell over without waiting for you:

- a container that's stopped, exited or unhealthy gets started or
  restarted (`docker_container_recover`);
- a VM or LXC that's stopped gets started (`proxmox_guest_recover`);
- a TrueNAS app that's stopped or crashed gets started or redeployed
  (`truenas_app_recover`).

Then Patch checks that it stayed up (state, health check, the last log
lines) and messages you in one go: what broke, what they did, whether it
held, and the real fix if a restart only treats the symptom ("jellyfin
was killed for running out of memory; I restarted it, and here's the
memory limit to set"). A recovery that runs from a trigger reaches you
on Discord, Telegram or the web, wherever you are.

Limits:

- At most 3 recoveries per container, guest or app in an hour. After
  that the tool refuses, and Patch stops and tells you, since something
  needs a real fix.
- Patch never brings back something you stopped on purpose or told them
  to leave alone. Tell them once ("I keep the minecraft VM off") and
  they remember.
- The recovery tools can only start, restart or redeploy. Stopping,
  rebooting, and anything that deletes or changes configuration still
  asks you first, or is written out as steps for you.

To have Patch ask before every recovery too, turn off **Fix common
problems on its own** in Settings → Homelab (the `homelab.autofix`
setting), or ask Patch to. `HOMELAB_READ_ONLY=true` removes the recovery
tools altogether.

## Staying ahead of problems

Patch offers two routines during setup. You can also ask for them any
time:

- **An issue watch.** A [trigger](triggers.md) checks `homelab_issues`
  every 5 minutes. When a new issue shows up, Patch investigates it,
  fixes it if a recovery is the obvious first step, and messages you with
  what was wrong, the likely cause, what they did and the real fix. Checking
  costs nothing; only a run with a new issue uses the model.
- **A weekly review.** Once a week Patch runs the overview, looks at
  what kept recurring, and suggests one improvement.

Patch sends up to 6 unprompted messages a day, and holds them during
quiet hours (22:00 to 08:00 in your timezone). Replies, approvals and
failures always get through. To change either, ask: "set your quiet
hours to midnight to 7" or "you can message me 10 times a day".

## Safety

- The plugin's keys live only in its container. Tool output never
  contains them, and errors drop URLs that could hold a password.
- `docker_inspect` never returns a container's environment variables.
- Everything the tools return (logs, alert text, names) reaches the
  model marked as outside data, so a log line can't instruct Patch.
- Only starting, restarting and redeploying run without asking, at most
  3 times an hour per target, and Patch tells you each time. Stopping
  anything asks you first, showing the exact call. Patch never runs destructive commands, and won't suggest
  one (pruning, deleting volumes, wiping disks) without a warning and a
  backup check.

## Upgrading from Juni

Thicket used to be a family of characters with Juni as the host. If your
`juniper.md` is the file Thicket shipped and you never edited it, it
becomes Patch on the next start, with your memories, routines and chats
intact (the host's id is still `juniper`). If you edited it, it's kept,
and Thicket tells you, at most once a month. To switch, move it out of
the characters folder and restart.
