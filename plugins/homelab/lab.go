package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// lab is everything the plugin was configured to watch.
type lab struct {
	cfg       *config
	cfgErr    error
	docker    []*docker
	proxmox   *proxmox
	truenas   *truenas
	portainer *portainer
	guard     *recoverGuard
}

func newLab(cfg *config, cfgErr error) *lab {
	l := &lab{cfg: cfg, cfgErr: cfgErr, guard: newRecoverGuard()}
	for _, h := range cfg.Docker {
		l.docker = append(l.docker, newDocker(h))
	}
	if cfg.Proxmox != nil {
		l.proxmox = newProxmox(cfg.Proxmox)
	}
	if cfg.TrueNAS != nil {
		l.truenas = newTrueNAS(cfg.TrueNAS)
	}
	if cfg.Portainer != nil {
		l.portainer = newPortainer(cfg.Portainer)
	}
	return l
}

func (l *lab) configured() bool {
	return len(l.docker) > 0 || l.proxmox != nil || l.truenas != nil || l.portainer != nil
}

// hasDocker reports whether any Docker host is set up, directly or
// through Portainer.
func (l *lab) hasDocker() bool { return len(l.docker) > 0 || l.portainer != nil }

// dockers is every Docker host: those set up directly, then Portainer's
// Docker environments. err is Portainer's, if it couldn't be asked.
func (l *lab) dockers(ctx context.Context) ([]*docker, error) {
	if l.portainer == nil {
		return l.docker, nil
	}
	taken := map[string]bool{}
	for _, d := range l.docker {
		taken[d.host.Name] = true
	}
	envs, err := l.portainer.dockers(ctx, taken)
	all := append(append([]*docker{}, l.docker...), envs...)
	return all, err
}

// issue is one thing that's wrong right now. Its id and text stay the
// same while the problem does, so Thicket's triggers (which fire on new
// or changed items) fire once when it starts, not on every check: no
// timestamps or exact percentages in here.
type issue struct {
	ID       string `json:"id"`
	Source   string `json:"source"`
	Severity string `json:"severity"` // critical or warning
	Summary  string `json:"summary"`
	Hint     string `json:"hint,omitempty"`
}

// issues checks every source at once. A source that can't be reached is
// itself an issue.
func (l *lab) issues(ctx context.Context) []issue {
	var (
		mu  sync.Mutex
		all []issue
		wg  sync.WaitGroup
	)
	add := func(is ...issue) {
		mu.Lock()
		all = append(all, is...)
		mu.Unlock()
	}
	ds, err := l.dockers(ctx)
	if err != nil {
		add(unreachable("portainer", "portainer", err))
	}
	for _, d := range ds {
		wg.Go(func() { add(l.dockerIssues(ctx, d)...) })
	}
	if l.proxmox != nil {
		wg.Go(func() { add(l.proxmoxIssues(ctx)...) })
	}
	if l.truenas != nil {
		wg.Go(func() { add(l.truenasIssues(ctx)...) })
	}
	wg.Wait()
	sort.Slice(all, func(i, j int) bool {
		if all[i].Severity != all[j].Severity {
			return all[i].Severity == "critical"
		}
		return all[i].ID < all[j].ID
	})
	return all
}

func unreachable(source, id string, err error) issue {
	return issue{ID: "unreachable:" + id, Source: source, Severity: "critical",
		Summary: fmt.Sprintf("can't check %s: %v", id, err), Hint: "check the address, the key, and that the plugin's container can reach it"}
}

func (l *lab) dockerIssues(ctx context.Context, d *docker) []issue {
	cs, err := d.containers(ctx)
	if err != nil {
		return []issue{unreachable("docker", "docker:"+d.host.Name, err)}
	}
	var out []issue
	for _, c := range cs {
		if c.Ignored {
			continue
		}
		id := "docker:" + d.host.Name + ":" + c.Name
		where := c.Name + " on " + d.host.Name
		switch {
		case c.State == "restarting":
			out = append(out, issue{ID: id + ":restarting", Source: "docker", Severity: "critical", Summary: where + " keeps restarting", Hint: "read its logs"})
		case c.State == "dead":
			out = append(out, issue{ID: id + ":dead", Source: "docker", Severity: "critical", Summary: where + " is dead (Docker couldn't stop or remove it cleanly)"})
		case c.State == "exited":
			if code, ok := exitCode(c.Status); ok && code != 0 {
				out = append(out, issue{ID: fmt.Sprintf("%s:exited:%d", id, code), Source: "docker", Severity: "warning",
					Summary: fmt.Sprintf("%s stopped with exit code %d%s", where, code, exitMeaning(code)), Hint: "read its logs and inspect it"})
			}
		case c.Health == "unhealthy":
			out = append(out, issue{ID: id + ":unhealthy", Source: "docker", Severity: "warning", Summary: where + " is failing its health check", Hint: "inspect it for the health check's output"})
		}
	}
	return out
}

func exitMeaning(code int) string {
	switch code {
	case 137:
		return " (killed: often out of memory)"
	case 139:
		return " (segfault)"
	case 143:
		return " (stopped by SIGTERM)"
	case 125, 126, 127:
		return " (couldn't start its command)"
	}
	return ""
}

func (l *lab) severityFor(used float64) (string, bool) {
	switch {
	case used >= 95:
		return "critical", true
	case used >= l.cfg.WarnPercent:
		return "warning", true
	}
	return "", false
}

func (l *lab) fullness(used float64) string {
	if used >= 95 {
		return "over 95% full"
	}
	return fmt.Sprintf("over %g%% full", l.cfg.WarnPercent)
}

func (l *lab) proxmoxIssues(ctx context.Context) []issue {
	p := l.proxmox
	_, nodes, err := p.nodes(ctx)
	if err != nil {
		return []issue{unreachable("proxmox", "proxmox", err)}
	}
	var out []issue
	for _, n := range nodes {
		if n.Status != "online" {
			out = append(out, issue{ID: "proxmox:node:" + n.Node + ":" + n.Status, Source: "proxmox", Severity: "critical", Summary: "Proxmox node " + n.Node + " is " + n.Status})
		}
	}
	if ss, err := p.storage(ctx); err != nil {
		out = append(out, unreachable("proxmox", "proxmox storage", err))
	} else {
		for _, s := range ss {
			name := s.Storage + " on " + s.Node
			if s.Shared == 1 {
				name = "shared storage " + s.Storage
			}
			if s.Status != "" && s.Status != "available" {
				out = append(out, issue{ID: "proxmox:storage:" + s.Node + ":" + s.Storage + ":" + s.Status, Source: "proxmox", Severity: "critical", Summary: name + " is " + s.Status})
				continue
			}
			if sev, ok := l.severityFor(pct(s.Disk, s.MaxDisk)); ok && s.MaxDisk > 0 {
				out = append(out, issue{ID: "proxmox:storage:" + s.Node + ":" + s.Storage + ":" + sev, Source: "proxmox", Severity: sev, Summary: name + " is " + l.fullness(pct(s.Disk, s.MaxDisk)), Hint: "look for old backups, snapshots and ISOs"})
			}
		}
	}
	if gs, err := p.guests(ctx); err == nil {
		checked := 0
		for _, g := range gs {
			label := fmt.Sprintf("%s %d (%s) on %s", map[string]string{"qemu": "VM", "lxc": "container"}[g.Type], g.VMID, g.Name, g.Node)
			if g.Status == "stopped" && checked < 25 {
				checked++
				if p.onboot(ctx, g) {
					out = append(out, issue{ID: fmt.Sprintf("proxmox:guest:%d:stopped", g.VMID), Source: "proxmox", Severity: "warning", Summary: label + " is stopped but set to start at boot"})
				}
			}
			if g.Type == "lxc" && g.MaxDisk > 0 {
				if sev, ok := l.severityFor(pct(g.Disk, g.MaxDisk)); ok {
					out = append(out, issue{ID: fmt.Sprintf("proxmox:guest:%d:disk:%s", g.VMID, sev), Source: "proxmox", Severity: sev, Summary: label + "'s root disk is " + l.fullness(pct(g.Disk, g.MaxDisk))})
				}
			}
		}
	}
	if ts, err := p.failedTasks(ctx, 24*time.Hour); err == nil {
		for _, t := range ts {
			what := t.Type
			if t.ID != "" {
				what += " " + t.ID
			}
			out = append(out, issue{ID: "proxmox:task:" + t.UPID, Source: "proxmox", Severity: "warning", Summary: fmt.Sprintf("Proxmox task %s on %s failed: %s", what, t.Node, clip(t.Status, 200))})
		}
	}
	return out
}

func (l *lab) truenasIssues(ctx context.Context) []issue {
	n := l.truenas
	var (
		pools  []tnPool
		alerts []tnAlert
		apps   []tnApp
	)
	err := n.session(ctx, func(call func(string, []any, any) error) error {
		if err := call("pool.query", nil, &pools); err != nil {
			return err
		}
		if err := call("alert.list", nil, &alerts); err != nil {
			return err
		}
		_ = call("app.query", nil, &apps) // apps are optional (no apps pool, older release)
		return nil
	})
	if err != nil {
		return []issue{unreachable("truenas", "truenas", err)}
	}
	var out []issue
	for _, p := range pools {
		if p.Status != "ONLINE" || !p.Healthy {
			out = append(out, issue{ID: "truenas:pool:" + p.Name + ":" + p.Status, Source: "truenas", Severity: "critical", Summary: "pool " + p.Name + " is " + strings.ToLower(p.Status) + " (not healthy)", Hint: "check which disk is failing before anything else"})
		}
		if sev, ok := l.severityFor(pct(p.Allocated, p.Size)); ok && p.Size > 0 {
			out = append(out, issue{ID: "truenas:pool:" + p.Name + ":full:" + sev, Source: "truenas", Severity: sev, Summary: "pool " + p.Name + " is " + l.fullness(pct(p.Allocated, p.Size)), Hint: "ZFS slows down past about 80%; look at snapshots first"})
		}
		if p.Scan != nil && p.Scan.Errors > 0 {
			out = append(out, issue{ID: fmt.Sprintf("truenas:pool:%s:scan-errors:%d", p.Name, p.Scan.Errors), Source: "truenas", Severity: "warning", Summary: fmt.Sprintf("the last %s of pool %s found %d errors", strings.ToLower(p.Scan.Function), p.Name, p.Scan.Errors)})
		}
	}
	for _, a := range apps {
		if strings.EqualFold(a.State, "CRASHED") {
			out = append(out, issue{ID: "truenas:app:" + a.Name + ":crashed", Source: "truenas", Severity: "critical", Summary: "TrueNAS app " + a.Name + " has crashed", Hint: "read its container logs; a redeploy often brings it back"})
		}
	}
	for _, a := range alerts {
		if !a.Dismissed && alertIsProblem(a) {
			sev := "warning"
			if lv := strings.ToUpper(a.Level); lv == "CRITICAL" || lv == "ALERT" || lv == "EMERGENCY" || lv == "ERROR" {
				sev = "critical"
			}
			out = append(out, issue{ID: "truenas:alert:" + a.UUID, Source: "truenas", Severity: sev, Summary: "TrueNAS: " + clip(a.Formatted, 300)})
		}
	}
	return out
}

// overview is a snapshot of the whole lab, for a check-up or to answer
// "how's everything doing?".
func (l *lab) overview(ctx context.Context) map[string]any {
	out := map[string]any{}
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	set := func(k string, v any) { mu.Lock(); out[k] = v; mu.Unlock() }
	if l.hasDocker() {
		wg.Go(func() {
			var hosts []map[string]any
			ds, perr := l.dockers(ctx)
			if perr != nil {
				hosts = append(hosts, map[string]any{"host": "portainer", "error": perr.Error()})
			}
			for _, d := range ds {
				h := map[string]any{"host": d.host.Name}
				if d.via != "" {
					h["via"] = d.via
				}
				cs, err := d.containers(ctx)
				if err != nil {
					h["error"] = err.Error()
				} else {
					running, unhealthy := 0, 0
					for _, c := range cs {
						if c.State == "running" {
							running++
						}
						if c.Health == "unhealthy" {
							unhealthy++
						}
					}
					h["containers"], h["running"], h["unhealthy"] = len(cs), running, unhealthy
					if info, err := d.info(ctx); err == nil {
						h["info"] = info
					}
				}
				hosts = append(hosts, h)
			}
			set("docker", hosts)
		})
	}
	if l.proxmox != nil {
		wg.Go(func() {
			pv := map[string]any{}
			nodes, _, err := l.proxmox.nodes(ctx)
			if err != nil {
				set("proxmox", map[string]any{"error": err.Error()})
				return
			}
			pv["nodes"] = nodes
			if gs, err := l.proxmox.guests(ctx); err == nil {
				counts := map[string]int{}
				for _, g := range gs {
					counts[g.Type+"_"+g.Status]++
				}
				pv["guests"] = counts
			}
			if ss, err := l.proxmox.storage(ctx); err == nil {
				var v []map[string]any
				for _, s := range ss {
					v = append(v, storageView(s))
				}
				pv["storage"] = v
			}
			set("proxmox", pv)
		})
	}
	if l.truenas != nil {
		wg.Go(func() {
			tv := map[string]any{}
			if sys, err := l.truenas.system(ctx); err != nil {
				set("truenas", map[string]any{"error": err.Error()})
				return
			} else {
				tv["system"] = sys
			}
			if ps, err := l.truenas.pools(ctx); err == nil {
				var v []map[string]any
				for _, p := range ps {
					v = append(v, poolView(p))
				}
				tv["pools"] = v
			}
			if as, err := l.truenas.apps(ctx); err == nil {
				counts := map[string]int{}
				for _, a := range as {
					counts[strings.ToLower(a.State)]++
				}
				tv["apps"] = counts
			}
			set("truenas", tv)
		})
	}
	wg.Wait()
	is := l.issues(ctx)
	if is == nil {
		is = []issue{}
	}
	out["issues"] = is
	out["storage_warn_percent"] = l.cfg.WarnPercent
	if l.cfgErr != nil {
		out["config_problems"] = l.cfgErr.Error()
	}
	return out
}

// findContainer resolves which Docker host a container is on: the host
// given, the only host there is, or the one host that has it.
func (l *lab) findContainer(ctx context.Context, host, name string) (*docker, error) {
	all, perr := l.dockers(ctx)
	if len(all) == 0 {
		if perr != nil {
			return nil, perr
		}
		return nil, fmt.Errorf("no Docker hosts are set up (HOMELAB_DOCKER_HOSTS or HOMELAB_PORTAINER_URL)")
	}
	if host != "" {
		for _, d := range all {
			if strings.EqualFold(d.host.Name, host) {
				return d, nil
			}
		}
		return nil, fmt.Errorf("no Docker host named %q (have: %s)", host, l.dockerNames())
	}
	if len(all) == 1 {
		return all[0], nil
	}
	var found []*docker
	for _, d := range all {
		cs, err := d.containers(ctx)
		if err != nil {
			continue
		}
		for _, c := range cs {
			if c.Name == name {
				found = append(found, d)
				break
			}
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return nil, fmt.Errorf("no container %q on any Docker host (%s)", name, l.dockerNames())
	}
	return nil, fmt.Errorf("%q is on more than one host: say which (%s)", name, l.dockerNames())
}

func (l *lab) dockerNames() string {
	var ns []string
	for _, d := range l.docker {
		ns = append(ns, d.host.Name)
	}
	if l.portainer != nil {
		for _, d := range l.portainer.cached() {
			ns = append(ns, d.host.Name)
		}
		if len(ns) == 0 {
			ns = append(ns, "Portainer's environments")
		}
	}
	return strings.Join(ns, ", ")
}
