package main

import (
	"context"
	"fmt"
	"strings"
	"time"
)

type tool struct {
	name, desc string
	props      map[string]any
	required   []string
	readOnly   bool
	run        func(ctx context.Context, a argReader) (string, error)
}

func (t tool) describe() map[string]any {
	props := t.props
	if props == nil {
		props = map[string]any{}
	}
	schema := map[string]any{"type": "object", "properties": props}
	if len(t.required) > 0 {
		schema["required"] = t.required
	}
	d := map[string]any{"name": t.name, "description": t.desc, "inputSchema": schema}
	if t.readOnly {
		d["annotations"] = map[string]any{"readOnlyHint": true}
	} else {
		d["annotations"] = map[string]any{"readOnlyHint": false, "destructiveHint": true}
	}
	return d
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}
func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}
func enumProp(desc string, vs ...string) map[string]any {
	return map[string]any{"type": "string", "description": desc, "enum": vs}
}

// tools lists what's configured: a source that isn't set up offers no
// tools, so the model isn't tempted to call them.
func (s *server) tools() []tool {
	l := s.lab
	ts := []tool{
		{name: "homelab_overview", readOnly: true,
			desc: "A snapshot of the whole homelab: every Docker host, Proxmox node, storage and TrueNAS pool that's set up, plus the current issues. Start here for a check-up or \"how's everything?\".",
			run: func(ctx context.Context, _ argReader) (string, error) {
				if !l.configured() {
					return notConfigured(l), nil
				}
				return asJSON(l.overview(ctx))
			}},
		{name: "homelab_issues", readOnly: true,
			desc: "What's wrong right now, as a JSON list (id, source, severity, summary, hint): containers restarting, crashed or unhealthy, Proxmox nodes offline, storage filling up, guests that should be running, failed backup tasks, unhealthy ZFS pools, TrueNAS alerts. An empty list means all clear. Watch this with a trigger to hear about problems as they start.",
			run: func(ctx context.Context, _ argReader) (string, error) {
				if !l.configured() {
					return "[]", nil
				}
				is := l.issues(ctx)
				if is == nil {
					is = []issue{}
				}
				return asJSON(is)
			}},
	}
	if len(l.docker) > 0 {
		hostProp := strProp("Docker host name (" + l.dockerNames() + "). Optional when the container's name is unique.")
		ts = append(ts,
			tool{name: "docker_containers", readOnly: true,
				desc:  "Lists containers on the Docker hosts (or one host): name, image, state, status, health, compose project.",
				props: map[string]any{"host": strProp("Only this host (" + l.dockerNames() + ").")},
				run: func(ctx context.Context, a argReader) (string, error) {
					var all []containerSummary
					var errs []string
					for _, d := range l.docker {
						if h := a.str("host"); h != "" && !strings.EqualFold(h, d.host.Name) {
							continue
						}
						cs, err := d.containers(ctx)
						if err != nil {
							errs = append(errs, err.Error())
							continue
						}
						all = append(all, cs...)
					}
					out := map[string]any{"containers": all}
					if all == nil {
						out["containers"] = []containerSummary{}
					}
					if errs != nil {
						out["errors"] = errs
					}
					return asJSON(out)
				}},
			tool{name: "docker_inspect", readOnly: true,
				desc:     "Details that help diagnose one container: state, exit code, OOM kill, restart policy and count, the last health checks' output, ports, mounts, networks, limits. Never its environment variables.",
				props:    map[string]any{"container": strProp("Container name or id."), "host": hostProp},
				required: []string{"container"},
				run: func(ctx context.Context, a argReader) (string, error) {
					name, err := checkContainer(a.str("container"))
					if err != nil {
						return "", err
					}
					d, err := l.findContainer(ctx, a.str("host"), name)
					if err != nil {
						return "", err
					}
					v, err := d.inspect(ctx, name)
					if err != nil {
						return "", err
					}
					return asJSON(v)
				}},
			tool{name: "docker_logs", readOnly: true,
				desc: "The last lines a container logged (stdout and stderr, with timestamps). Narrow it with since_minutes or contains.",
				props: map[string]any{"container": strProp("Container name or id."), "host": hostProp,
					"lines":         intProp("How many lines from the end (default 100, at most 1000)."),
					"since_minutes": intProp("Only lines from the last N minutes."),
					"contains":      strProp("Only lines containing this text (case-insensitive), e.g. error.")},
				required: []string{"container"},
				run: func(ctx context.Context, a argReader) (string, error) {
					name, err := checkContainer(a.str("container"))
					if err != nil {
						return "", err
					}
					d, err := l.findContainer(ctx, a.str("host"), name)
					if err != nil {
						return "", err
					}
					lines := a.num("lines", 100, 1, 1000)
					tail := lines
					if a.str("contains") != "" {
						tail = 5000 // filter a longer stretch
					}
					out, err := d.logs(ctx, name, tail, time.Duration(a.num("since_minutes", 0, 0, 60*24*30))*time.Minute)
					if err != nil {
						return "", err
					}
					return filterLines(out, a.str("contains"), lines), nil
				}},
		)
		if !l.cfg.ReadOnly {
			ts = append(ts, tool{name: "docker_container_action",
				desc:     "Starts, stops or restarts a container. Asks the person first. Say why before you ask.",
				props:    map[string]any{"container": strProp("Container name or id."), "host": hostProp, "action": enumProp("What to do.", "restart", "start", "stop")},
				required: []string{"container", "action"},
				run: func(ctx context.Context, a argReader) (string, error) {
					name, err := checkContainer(a.str("container"))
					if err != nil {
						return "", err
					}
					d, err := l.findContainer(ctx, a.str("host"), name)
					if err != nil {
						return "", err
					}
					act := a.str("action")
					if err := d.action(ctx, name, act); err != nil {
						return "", err
					}
					return fmt.Sprintf("Done: %s %s on %s. Check its state again in a moment to see whether it stays up.", pastTense(act), name, d.host.Name), nil
				}})
		}
	}
	if p := l.proxmox; p != nil {
		ts = append(ts,
			tool{name: "proxmox_nodes", readOnly: true, desc: "Proxmox VE nodes: online or not, CPU and memory use, uptime.",
				run: func(ctx context.Context, _ argReader) (string, error) {
					v, _, err := p.nodes(ctx)
					if err != nil {
						return "", err
					}
					return asJSON(v)
				}},
			tool{name: "proxmox_guests", readOnly: true, desc: "Every VM (qemu) and LXC container on the Proxmox cluster: id, name, node, status, CPU, memory, uptime.",
				run: func(ctx context.Context, _ argReader) (string, error) {
					gs, err := p.guests(ctx)
					if err != nil {
						return "", err
					}
					out := []map[string]any{}
					for _, g := range gs {
						out = append(out, guestView(g))
					}
					return asJSON(out)
				}},
			tool{name: "proxmox_storage", readOnly: true, desc: "Proxmox storage (local, LVM, ZFS, NFS, PBS...): status, size, how full.",
				run: func(ctx context.Context, _ argReader) (string, error) {
					ss, err := p.storage(ctx)
					if err != nil {
						return "", err
					}
					out := []map[string]any{}
					for _, s := range ss {
						out = append(out, storageView(s))
					}
					return asJSON(out)
				}},
			tool{name: "proxmox_failed_tasks", readOnly: true, desc: "Proxmox tasks (backups, replication, migrations...) that failed recently.",
				props: map[string]any{"hours": intProp("How far back (default 24, at most 720).")},
				run: func(ctx context.Context, a argReader) (string, error) {
					ts, err := p.failedTasks(ctx, time.Duration(a.num("hours", 24, 1, 720))*time.Hour)
					if err != nil {
						return "", err
					}
					out := []map[string]any{}
					for _, t := range ts {
						out = append(out, taskView(t))
					}
					return asJSON(out)
				}},
		)
		if !l.cfg.ReadOnly {
			ts = append(ts, tool{name: "proxmox_guest_action",
				desc:     "Starts, shuts down (cleanly), reboots or stops (hard) a Proxmox VM or container, by vmid or name. Asks the person first. Prefer shutdown over stop.",
				props:    map[string]any{"guest": strProp("The vmid (e.g. 101) or the guest's name."), "action": enumProp("What to do.", "start", "shutdown", "reboot", "stop")},
				required: []string{"guest", "action"},
				run: func(ctx context.Context, a argReader) (string, error) {
					g, err := p.guestAction(ctx, a.str("guest"), a.str("action"))
					if err != nil {
						return "", err
					}
					return fmt.Sprintf("Proxmox accepted: %s %d (%s) on %s. It runs as a task; check the guest's status in a moment.", a.str("action"), g.VMID, g.Name, g.Node), nil
				}})
		}
	}
	if n := l.truenas; n != nil {
		ts = append(ts,
			tool{name: "truenas_pools", readOnly: true, desc: "TrueNAS ZFS pools: status, health, how full, the last scrub and its errors.",
				run: func(ctx context.Context, _ argReader) (string, error) {
					ps, err := n.pools(ctx)
					if err != nil {
						return "", err
					}
					out := []map[string]any{}
					for _, p := range ps {
						out = append(out, poolView(p))
					}
					return asJSON(out)
				}},
			tool{name: "truenas_alerts", readOnly: true, desc: "TrueNAS's own alerts that haven't been dismissed (disk SMART errors, failed replication, certificates, updates...).",
				run: func(ctx context.Context, _ argReader) (string, error) {
					as, err := n.alerts(ctx)
					if err != nil {
						return "", err
					}
					out := []map[string]any{}
					for _, a := range as {
						out = append(out, alertView(a))
					}
					return asJSON(out)
				}},
		)
	}
	return ts
}

func notConfigured(l *lab) string {
	msg := "Nothing is set up for the homelab plugin to watch yet. In its container's environment (docker-compose.yml, the homelab service) set any of: HOMELAB_DOCKER_HOSTS (name=tcp://host:2375 through a docker-socket-proxy), HOMELAB_PROXMOX_URL with HOMELAB_PROXMOX_TOKEN, HOMELAB_TRUENAS_URL with HOMELAB_TRUENAS_API_KEY, then restart it. docs/homelab.md has the details."
	if l.cfgErr != nil {
		msg += " Problems with what's there now: " + l.cfgErr.Error()
	}
	return msg
}

func pastTense(a string) string {
	switch a {
	case "stop":
		return "stopped"
	case "start":
		return "started"
	}
	return a + "ed"
}

// filterLines keeps the last n lines, only those containing text if it's
// given, and caps the result at 16 KB from the end.
func filterLines(s, contains string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if contains != "" {
		c := strings.ToLower(contains)
		kept := lines[:0]
		for _, l := range lines {
			if strings.Contains(strings.ToLower(l), c) {
				kept = append(kept, l)
			}
		}
		lines = kept
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	out := strings.Join(lines, "\n")
	if len(out) > 16<<10 {
		out = "[earlier lines cut]\n" + out[len(out)-16<<10:]
	}
	if strings.TrimSpace(out) == "" {
		return "(no matching log lines)"
	}
	return out
}
