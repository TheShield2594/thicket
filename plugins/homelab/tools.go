package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

type tool struct {
	name, desc string
	props      map[string]any
	required   []string
	readOnly   bool
	// autofix: a safe recovery (start or restart something that should be
	// running) the bot may do on its own when its owner allows that.
	// Thicket honours the hint only from its own plugins.
	autofix bool
	run     func(ctx context.Context, a argReader) (string, error)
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
	switch {
	case t.readOnly:
		d["annotations"] = map[string]any{"readOnlyHint": true}
	case t.autofix:
		d["annotations"] = map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true}
		d["_meta"] = map[string]any{autofixHint: true}
	default:
		d["annotations"] = map[string]any{"readOnlyHint": false, "destructiveHint": true}
	}
	return d
}

// autofixHint marks a recovery tool in its _meta (docs/plugins.md).
const autofixHint = "thicket/autofix"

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
	ts = append(ts, tool{name: "homelab_snapshot", readOnly: true,
		desc:  "For Thicket's own history of the lab (docs/homelab.md).",
		props: map[string]any{"full": map[string]any{"type": "boolean", "description": "Also the numbers and the setup, not only the issues."}},
		run: func(ctx context.Context, a argReader) (string, error) {
			return compactJSON(l.snapshot(ctx, a.yes("full")))
		}})
	if len(l.cfg.Checks) > 0 {
		ts = append(ts, tool{name: "homelab_checks", readOnly: true,
			desc: "Runs the outside-in checks now: does each site load, port answer, name resolve, and how many days its certificate has left.",
			run: func(ctx context.Context, _ argReader) (string, error) {
				return asJSON(l.runChecks(ctx))
			}})
	}
	ts = append(ts, l.jobTools()...)
	if l.hasDocker() {
		ts = append(ts, l.updateTools()...)
		hostProp := strProp("Docker host name (" + l.dockerNames() + "). Optional when the container's name is unique.")
		ts = append(ts,
			tool{name: "docker_containers", readOnly: true,
				desc:  "Lists containers on the Docker hosts (or one host): name, image, state, status, health, compose project.",
				props: map[string]any{"host": strProp("Only this host (" + l.dockerNames() + ").")},
				run: func(ctx context.Context, a argReader) (string, error) {
					var all []containerSummary
					var errs []string
					ds, perr := l.dockers(ctx)
					if perr != nil {
						errs = append(errs, perr.Error())
					}
					for _, d := range ds {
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
			ts = append(ts, tool{name: "docker_container_recover", autofix: true,
				desc:     "Recovers a container that should be running: start it if it's stopped, restart it if it's hung, unhealthy or crash-looping. You may do this on your own when your owner allows auto-fix; afterwards check it stays up and tell them what you did and why. Refused after 3 recoveries of the same container in an hour: then it needs a real fix.",
				props:    map[string]any{"container": strProp("Container name or id."), "host": hostProp, "action": enumProp("start (it's stopped) or restart (it's running but broken).", "start", "restart")},
				required: []string{"container", "action"},
				run: func(ctx context.Context, a argReader) (string, error) {
					name, err := checkContainer(a.str("container"))
					if err != nil {
						return "", err
					}
					act := a.str("action")
					if act != "start" && act != "restart" {
						return "", errors.New("action must be start or restart")
					}
					d, err := l.findContainer(ctx, a.str("host"), name)
					if err != nil {
						return "", err
					}
					release, ok := l.jobs.hold("docker:" + d.host.Name)
					if !ok {
						return "", errUpdating
					}
					defer release()
					if err := l.guard.allow("container " + name + " on " + d.host.Name); err != nil {
						return "", err
					}
					if err := d.action(ctx, name, act); err != nil {
						return "", err
					}
					return fmt.Sprintf("Done: %s %s on %s. Check its state and logs again in a minute to see whether it stays up.", pastTense(act), name, d.host.Name), nil
				}})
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
					release, ok := l.jobs.hold("docker:" + d.host.Name)
					if !ok {
						return "", errUpdating
					}
					defer release()
					act := a.str("action")
					if err := d.action(ctx, name, act); err != nil {
						return "", err
					}
					return fmt.Sprintf("Done: %s %s on %s. Check its state again in a moment to see whether it stays up.", pastTense(act), name, d.host.Name), nil
				}})
		}
	}
	if p := l.proxmox; p != nil {
		ts = append(ts, tool{name: "proxmox_backups", readOnly: true, desc: "Proxmox backup jobs (on or off, schedule, what they cover), guests no job covers, and the backups that ran in the last two weeks.",
			run: func(ctx context.Context, _ argReader) (string, error) {
				v, err := p.backupReport(ctx)
				if err != nil {
					return "", err
				}
				return asJSON(v)
			}})
		if l.cfg.Drills && !l.cfg.ReadOnly {
			ts = append(ts, tool{name: "proxmox_restore_drill",
				desc:     "Proves a guest's newest backup works: restores it to a spare id, without network or host devices, boots it, checks it came up and deletes the copy. The real guest isn't touched. Asks the person first. Takes minutes to an hour; follow it with homelab_job.",
				props:    map[string]any{"guest": strProp("The vmid (e.g. 101) or the guest's name.")},
				required: []string{"guest"},
				run: func(ctx context.Context, a argReader) (string, error) {
					j, err := l.startDrill(ctx, a.str("guest"))
					if err != nil {
						return "", err
					}
					return l.jobAnswer(ctx, j.ID, jobWait)
				}})
		}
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
			ts = append(ts, tool{name: "proxmox_guest_recover", autofix: true,
				desc:     "Starts a stopped Proxmox VM or container that should be running (set to start at boot, or one the person relies on). You may do this on your own when your owner allows auto-fix; then check it came up and tell them. Refused after 3 starts of the same guest in an hour.",
				props:    map[string]any{"guest": strProp("The vmid (e.g. 101) or the guest's name.")},
				required: []string{"guest"},
				run: func(ctx context.Context, a argReader) (string, error) {
					g, err := p.findGuest(ctx, a.str("guest"))
					if err != nil {
						return "", err
					}
					if g.Status == "running" {
						return fmt.Sprintf("%d (%s) is already running: nothing to do.", g.VMID, g.Name), nil
					}
					if err := l.guard.allow(fmt.Sprintf("guest %d", g.VMID)); err != nil {
						return "", err
					}
					if _, err := p.guestAction(ctx, fmt.Sprint(g.VMID), "start"); err != nil {
						return "", err
					}
					return fmt.Sprintf("Proxmox accepted: start %d (%s) on %s. Check its status in a moment.", g.VMID, g.Name, g.Node), nil
				}})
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
			tool{name: "truenas_apps", readOnly: true, desc: "TrueNAS apps (25.04+): name, state (running, deploying, stopped, crashed), version, whether an upgrade is available.",
				run: func(ctx context.Context, _ argReader) (string, error) {
					as, err := n.apps(ctx)
					if err != nil {
						return "", err
					}
					out := []map[string]any{}
					for _, a := range as {
						out = append(out, appView(a))
					}
					return asJSON(out)
				}},
		)
		if !l.cfg.ReadOnly {
			ts = append(ts,
				tool{name: "truenas_app_recover", autofix: true,
					desc:     "Recovers a TrueNAS app that should be running: start it if it's stopped, redeploy it (recreate its containers with the same settings) if it crashed. You may do this on your own when your owner allows auto-fix; then check it and tell them. Refused after 3 recoveries of the same app in an hour.",
					props:    map[string]any{"app": strProp("The app's name."), "action": enumProp("start or redeploy.", "start", "redeploy")},
					required: []string{"app", "action"},
					run: func(ctx context.Context, a argReader) (string, error) {
						act := a.str("action")
						if act != "start" && act != "redeploy" {
							return "", errors.New("action must be start or redeploy")
						}
						if err := l.guard.allow("app " + a.str("app")); err != nil {
							return "", err
						}
						if err := n.appAction(ctx, a.str("app"), act); err != nil {
							return "", err
						}
						return fmt.Sprintf("TrueNAS accepted: %s %s. It runs as a job; check truenas_apps in a minute.", act, a.str("app")), nil
					}},
				tool{name: "truenas_app_action",
					desc:     "Starts, stops or redeploys a TrueNAS app. Asks the person first.",
					props:    map[string]any{"app": strProp("The app's name."), "action": enumProp("What to do.", "start", "stop", "redeploy")},
					required: []string{"app", "action"},
					run: func(ctx context.Context, a argReader) (string, error) {
						if err := n.appAction(ctx, a.str("app"), a.str("action")); err != nil {
							return "", err
						}
						return fmt.Sprintf("TrueNAS accepted: %s %s. It runs as a job; check truenas_apps in a minute.", a.str("action"), a.str("app")), nil
					}},
			)
		}
	}
	if pt := l.portainer; pt != nil {
		ts = append(ts,
			tool{name: "portainer_environments", readOnly: true, desc: "Portainer's environments (endpoints): id, name, type, up or down. Each Docker environment is also a host for the docker_* tools.",
				run: func(ctx context.Context, _ argReader) (string, error) {
					es, err := pt.endpoints(ctx)
					if err != nil {
						return "", err
					}
					out := []map[string]any{}
					for _, e := range es {
						kind := map[int]string{1: "docker", 2: "docker-agent", 3: "azure", 4: "edge-agent", 5: "kubernetes", 6: "kubernetes-agent", 7: "kubernetes-edge"}[e.Type]
						out = append(out, map[string]any{"id": e.ID, "name": e.Name, "type": kind, "up": e.Status == 1, "docker_host": hostSlug(e.Name)})
					}
					return asJSON(out)
				}},
			tool{name: "portainer_stacks", readOnly: true, desc: "Portainer stacks: id, name, compose or swarm, active or inactive, environment, git source if any, last update, and the names (not values) of its environment variables.",
				run: func(ctx context.Context, _ argReader) (string, error) {
					ss, err := pt.stacks(ctx)
					if err != nil {
						return "", err
					}
					envs := map[int]string{}
					if es, err := pt.endpoints(ctx); err == nil {
						for _, e := range es {
							envs[e.ID] = e.Name
						}
					}
					out := []map[string]any{}
					for _, st := range ss {
						out = append(out, stackView(st, envs))
					}
					return asJSON(out)
				}},
			tool{name: "portainer_stack_file", readOnly: true, desc: "A Portainer stack's compose file, to diagnose it or suggest a change. Values that look like passwords, tokens or keys are hidden.",
				props:    map[string]any{"stack": strProp("Stack id or name.")},
				required: []string{"stack"},
				run: func(ctx context.Context, a argReader) (string, error) {
					st, err := pt.findStack(ctx, a.str("stack"))
					if err != nil {
						return "", err
					}
					f, err := pt.stackFile(ctx, st.ID)
					if err != nil {
						return "", err
					}
					return clip(redactCompose(f), 32<<10), nil
				}},
		)
		if !l.cfg.ReadOnly {
			ts = append(ts, tool{name: "portainer_stack_action",
				desc:     "Starts, stops or redeploys a Portainer stack. A redeploy pulls its images again and recreates it with the same file and environment (it's how you update a stack). Asks the person first.",
				props:    map[string]any{"stack": strProp("Stack id or name."), "action": enumProp("What to do.", "start", "stop", "redeploy")},
				required: []string{"stack", "action"},
				run: func(ctx context.Context, a argReader) (string, error) {
					st, err := pt.stackAction(ctx, a.str("stack"), a.str("action"))
					if err != nil {
						return "", err
					}
					return fmt.Sprintf("Portainer accepted: %s stack %s (id %d). Check its containers in a moment.", a.str("action"), st.Name, st.ID), nil
				}})
		}
	}
	return ts
}

func notConfigured(l *lab) string {
	msg := "Nothing is set up for the homelab plugin to watch yet. In its container's environment (docker-compose.yml, the homelab service) set any of: HOMELAB_DOCKER_HOSTS (name=tcp://host:2375 through a docker-socket-proxy), HOMELAB_PROXMOX_URL with HOMELAB_PROXMOX_TOKEN, HOMELAB_TRUENAS_URL with HOMELAB_TRUENAS_API_KEY, HOMELAB_PORTAINER_URL with HOMELAB_PORTAINER_API_KEY, then restart it. docs/homelab.md has the details."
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
