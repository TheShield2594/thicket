package main

import (
	"context"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
)

// What depends on what. When the NAS goes down, everything on it breaks
// too: only the root cause is reported, and it lists what it took down.
//
// Things are named by target: "docker:HOST", "docker:HOST:CONTAINER",
// "proxmox", "proxmox:node:NODE", "proxmox:guest:VMID",
// "proxmox:storage:NAME", "truenas", "truenas:pool:P", "truenas:app:A",
// "portainer", "check:NAME". Part of the map is known (a container needs
// its host, a guest its node); a Docker host with the same name as a
// Proxmox guest runs on that guest; the rest is in HOMELAB_DEPENDS.

type depGraph map[string][]string // child -> what it needs

func (g depGraph) add(child, parent string) {
	if child == "" || parent == "" || child == parent {
		return
	}
	for _, p := range g[child] {
		if p == parent {
			return
		}
	}
	g[child] = append(g[child], parent)
}

// builtinParent is what a target needs by its very name.
func builtinParent(t string) string {
	p := strings.SplitN(t, ":", 3)
	switch {
	case len(p) == 3 && p[0] == "docker":
		return "docker:" + p[1]
	case len(p) == 3 && (p[0] == "truenas" || p[0] == "proxmox"):
		return p[0]
	}
	return ""
}

// parents is everything t needs directly.
func (g depGraph) parents(t string) []string {
	out := append([]string(nil), g[t]...)
	if p := builtinParent(t); p != "" {
		out = append(out, p)
	}
	return out
}

// parseDepends reads HOMELAB_DEPENDS: "check:jellyfin=docker:media:jellyfin,
// docker:media=truenas" (the left side needs the right side).
func parseDepends(v string) (depGraph, error) {
	g := depGraph{}
	for _, part := range splitList(v) {
		child, parent, ok := strings.Cut(part, "=")
		child, parent = strings.TrimSpace(child), strings.TrimSpace(parent)
		if !ok || !validTarget(child) || !validTarget(parent) {
			return g, fmt.Errorf("HOMELAB_DEPENDS: %q isn't thing=what-it-needs, such as docker:media=truenas", part)
		}
		g.add(child, parent)
	}
	return g, nil
}

func validTarget(t string) bool {
	kind, rest, _ := strings.Cut(t, ":")
	switch kind {
	case "docker", "check":
		return rest != ""
	case "proxmox", "truenas", "portainer":
		return true
	}
	return false
}

// correlate sets CausedBy on each issue whose target needs something that
// is itself down, and lists what each root cause took with it.
func correlate(is []issue, g depGraph) []issue {
	down := map[string]string{} // target -> id of the issue that says it's down
	for _, i := range is {
		if i.down && i.target != "" {
			if _, ok := down[i.target]; !ok {
				down[i.target] = i.ID
			}
		}
	}
	cause := map[string]string{}
	for _, i := range is {
		if root := rootCause(i.target, down, g); root != "" && root != i.ID {
			cause[i.ID] = root
		}
	}
	// Things that need each other explain each other away: one of them has
	// to stay, always the same one.
	for _, i := range is {
		path, seen := []string{}, map[string]int{}
		for id := i.ID; id != ""; id = cause[id] {
			if at, again := seen[id]; again {
				delete(cause, slices.Min(path[at:]))
				break
			}
			seen[id] = len(path)
			path = append(path, id)
		}
	}
	affects, critical := map[string][]string{}, map[string]bool{}
	for n := range is {
		root := cause[is[n].ID]
		for cause[root] != "" {
			root = cause[root]
		}
		if root == "" {
			continue
		}
		is[n].CausedBy = root
		affects[root] = append(affects[root], is[n].Summary)
		critical[root] = critical[root] || is[n].Severity == "critical"
	}
	for n := range is {
		a := affects[is[n].ID]
		sort.Strings(a)
		if len(a) > 20 {
			a = append(a[:20], fmt.Sprintf("and %d more", len(a)-20))
		}
		is[n].Affects = a
		if critical[is[n].ID] { // as bad as the worst it took down
			is[n].Severity = "critical"
		}
	}
	return is
}

// rootCause follows what t needs upwards and returns the id of the
// furthest thing that's down, or "".
func rootCause(t string, down map[string]string, g depGraph) string {
	seen := map[string]bool{t: true}
	root := ""
	for level := g.parents(t); len(level) > 0; {
		var next []string
		sort.Strings(level)
		found := ""
		for _, p := range level {
			if seen[p] {
				continue
			}
			seen[p] = true
			if id := down[p]; id != "" && found == "" {
				found = id
			}
			next = append(next, g.parents(p)...)
		}
		if found != "" {
			root = found
		}
		level = next
	}
	return root
}

// roots is the issues nothing else explains.
func roots(is []issue) []issue {
	var out []issue
	for _, i := range is {
		if i.CausedBy == "" {
			out = append(out, i)
		}
	}
	return out
}

// ignored reports whether an issue id matches HOMELAB_IGNORE (exact, or
// with * wildcards).
func ignored(id string, patterns []string) bool {
	// path.Match's * stops at a slash; ids can hold one.
	id = strings.ReplaceAll(id, "/", "\x00")
	for _, p := range patterns {
		if ok, _ := path.Match(strings.ReplaceAll(p, "/", "\x00"), id); ok {
			return true
		}
	}
	return false
}

// splitList splits a setting on commas, spaces and new lines.
func splitList(v string) []string {
	return strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '\n' || r == ' ' || r == '\t' })
}

// depsCache keeps which guest runs where between checks, so the map still
// holds while Proxmox itself is what's down.
type depsCache struct {
	mu     sync.Mutex
	guests []pveGuest
}

// dependencies is the whole map as it is now.
func (l *lab) dependencies(ctx context.Context) depGraph {
	g := depGraph{}
	for c, ps := range l.cfg.Depends {
		for _, p := range ps {
			g.add(c, p)
		}
	}
	for _, gs := range l.guestsCached(ctx) {
		guest := fmt.Sprintf("proxmox:guest:%d", gs.VMID)
		g.add(guest, "proxmox:node:"+gs.Node)
		for _, d := range l.docker {
			if strings.EqualFold(d.host.Name, gs.Name) {
				g.add("docker:"+d.host.Name, guest)
			}
		}
		if l.portainer != nil {
			for _, d := range l.portainer.cached() {
				if strings.EqualFold(d.host.Name, hostSlug(gs.Name)) {
					g.add("docker:"+d.host.Name, guest)
				}
			}
		}
	}
	if l.portainer != nil {
		for _, d := range l.portainer.cached() {
			g.add("docker:"+d.host.Name, "portainer")
		}
	}
	return g
}

func (l *lab) guestsCached(ctx context.Context) []pveGuest {
	if l.proxmox == nil {
		return nil
	}
	gs, err := l.proxmox.guests(ctx)
	l.deps.mu.Lock()
	defer l.deps.mu.Unlock()
	if err == nil {
		l.deps.guests = append([]pveGuest(nil), gs...)
	}
	return l.deps.guests
}

// guestOf is the Proxmox guest a Docker host runs on, if it's known.
func (l *lab) guestOf(ctx context.Context, host string) (pveGuest, bool) {
	g := l.dependencies(ctx)
	l.deps.mu.Lock()
	defer l.deps.mu.Unlock()
	for _, p := range g["docker:"+host] {
		for _, gs := range l.deps.guests {
			if p == fmt.Sprintf("proxmox:guest:%d", gs.VMID) {
				return gs, true
			}
		}
	}
	return pveGuest{}, false
}
