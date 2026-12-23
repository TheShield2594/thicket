package main

import (
	"context"
	"time"
)

func (l *lab) jobAnswer(ctx context.Context, id string, wait time.Duration) (string, error) {
	j, err := l.jobs.wait(ctx, id, wait)
	if err != nil {
		return "", err
	}
	out := map[string]any{"job": j}
	if j.State == jobRunning {
		out["next"] = "still running: call homelab_job with this id until it ends, then tell the person how it went. If you have to stop first, say it's running: they hear how it ended either way"
	} else {
		l.jobs.told(id)
	}
	return asJSON(out)
}

// jobTools follows background work. It's offered only where some can be
// started.
func (l *lab) jobTools() []tool {
	if l.cfg.ReadOnly || !l.hasDocker() && !(l.proxmox != nil && l.cfg.Drills) {
		return nil
	}
	return []tool{{name: "homelab_job", readOnly: true,
		desc:     "How a background job (an update or a restore drill) is going: its state (running, ok, rolled_back, failed) and steps. Waits up to 45 seconds for it to end.",
		props:    map[string]any{"id": strProp("The job's id.")},
		required: []string{"id"},
		run: func(ctx context.Context, a argReader) (string, error) {
			return l.jobAnswer(ctx, a.str("id"), jobWait)
		}}}
}

func (l *lab) updateTools() []tool {
	hostProp := strProp("Docker host name (" + l.dockerNames() + "). Optional when the container's name is unique.")
	find := func(ctx context.Context, a argReader) (*docker, string, error) {
		name, err := checkContainer(a.str("container"))
		if err != nil {
			return nil, "", err
		}
		d, err := l.findContainer(ctx, a.str("host"), name)
		return d, name, err
	}
	ts := []tool{
		{name: "docker_updates", readOnly: true,
			desc:  "Which running containers have a newer image behind their tag, and which couldn't be checked and why (pinned, private, built locally). Changes nothing.",
			props: map[string]any{"host": strProp("Only this host (" + l.dockerNames() + ").")},
			run: func(ctx context.Context, a argReader) (string, error) {
				av, un, cur, err := l.updates(ctx, a.str("host"))
				if err != nil {
					return "", err
				}
				return asJSON(map[string]any{"updates": av, "up_to_date": cur, "not_checked": un})
			}},
		{name: "docker_update_plan", readOnly: true,
			desc:     "What updating one container would bring: its version now and the new one, the release notes in between, when its host was last backed up, and anything that makes it risky. Read it before every update and sum it up for the person, breaking changes and changed defaults first.",
			props:    map[string]any{"container": strProp("Container name or id."), "host": hostProp},
			required: []string{"container"},
			run: func(ctx context.Context, a argReader) (string, error) {
				d, name, err := find(ctx, a)
				if err != nil {
					return "", err
				}
				v, err := l.updatePlan(ctx, d, name)
				if err != nil {
					return "", err
				}
				return asJSON(v)
			}},
	}
	if l.cfg.ReadOnly {
		return ts
	}
	return append(ts, tool{name: "docker_container_update",
		desc: "Updates one container to the image reviewed in docker_update_plan: pulls it, recreates the container with the same settings and volumes, watches that it stays healthy, and puts the old one back if it doesn't. Asks the person first. For a stack kept in Portainer or git with pinned versions, change the file there instead.",
		props: map[string]any{"container": strProp("Container name or id."), "host": hostProp, "digest": strProp("new_digest from docker_update_plan."),
			"backup_ok": map[string]any{"type": "boolean", "description": "True only if the person said its data is backed up or doesn't matter. Needed when no recent backup is known."}},
		required: []string{"container", "digest"},
		run: func(ctx context.Context, a argReader) (string, error) {
			d, name, err := find(ctx, a)
			if err != nil {
				return "", err
			}
			j, err := l.startUpdate(ctx, d, name, a.str("digest"), a.yes("backup_ok"))
			if err != nil {
				return "", err
			}
			return l.jobAnswer(ctx, j.ID, jobWait)
		}})
}
