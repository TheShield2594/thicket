package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// homelab_snapshot feeds Thicket's own history of the lab: every issue
// (the explained ones too), numbers worth a trend, and how everything is
// set up, so a change can be noticed. It's called by code on a clock, and
// never offered to the model.

// sample is one number worth following.
type sample struct {
	Metric string  `json:"metric"`
	Label  string  `json:"label"`
	Kind   string  `json:"kind"` // disk or memory
	Used   float64 `json:"used"` // bytes
	Total  float64 `json:"total"`
}

// item is one thing and how it's set up. Attrs never hold a secret:
// container environments aren't read, and stack files are redacted.
type item struct {
	Key   string            `json:"key"`
	Scope string            `json:"scope"`
	Name  string            `json:"name"`
	Attrs map[string]string `json:"attrs"`
	// Partial: some attributes couldn't be read this time, so one that's
	// missing hasn't necessarily been removed.
	Partial bool `json:"partial,omitempty"`
}

type snapshot struct {
	Issues  []issue  `json:"issues"`
	Samples []sample `json:"samples,omitempty"`
	Items   []item   `json:"items,omitempty"`
	// Scopes that were read in full: something missing from one of these
	// is gone, not just out of reach.
	Scopes []string `json:"scopes,omitempty"`
	Jobs   []job    `json:"jobs,omitempty"`
}

type collector struct {
	mu   sync.Mutex
	snap *snapshot
}

func (c *collector) sample(kind, metric, label string, used, total int64) {
	if used <= 0 {
		return
	}
	c.mu.Lock()
	c.snap.Samples = append(c.snap.Samples, sample{metric, label, kind, float64(used), float64(max(total, 0))})
	c.mu.Unlock()
}

func (c *collector) items(scope string, is []item) {
	c.mu.Lock()
	c.snap.Items = append(c.snap.Items, is...)
	c.snap.Scopes = append(c.snap.Scopes, scope)
	c.mu.Unlock()
}

func (l *lab) snapshot(ctx context.Context, full bool) *snapshot {
	// Thicket waits a minute. Issues matter most: the rest gets what time
	// is left, and what isn't read by then is left out.
	ctx, cancel := context.WithDeadline(ctx, time.Now().Add(l.snapshotFor))
	defer cancel()
	s := &snapshot{Jobs: l.jobs.finished()}
	if s.Issues = l.allIssues(ctx); s.Issues == nil {
		s.Issues = []issue{}
	}
	if !full {
		return s
	}
	c := &collector{snap: s}
	var wg sync.WaitGroup
	ds, _ := l.dockers(ctx)
	for _, d := range ds {
		wg.Go(func() { d.collect(ctx, c) })
	}
	if l.proxmox != nil {
		wg.Go(func() { l.proxmox.collect(ctx, c) })
	}
	if l.truenas != nil {
		wg.Go(func() { l.truenas.collect(ctx, c) })
	}
	if l.portainer != nil {
		wg.Go(func() { l.portainer.collect(ctx, c) })
	}
	wg.Wait()
	return s
}

// each runs f for every element, a few at a time.
func each[T any](xs []T, n int, f func(T)) {
	sem := make(chan struct{}, n)
	var wg sync.WaitGroup
	for _, x := range xs {
		sem <- struct{}{}
		wg.Go(func() { defer func() { <-sem }(); f(x) })
	}
	wg.Wait()
}

func (d *docker) collect(ctx context.Context, c *collector) {
	cs, err := d.containers(ctx)
	if err != nil {
		return
	}
	scope := "docker:" + d.host.Name
	var is []item
	var up []containerSummary
	for _, x := range cs {
		// One-off runs and the halves of an update come and go.
		if x.Ignored || truthy(x.labels["com.docker.compose.oneoff"]) || strings.HasSuffix(x.Name, oldSuffix) || composeTemp.MatchString(x.Name) {
			continue
		}
		at := map[string]string{"image": x.Image, "image id": shortID(x.imageID)}
		if v := x.labels["org.opencontainers.image.version"]; v != "" {
			at["version"] = clip(v, 80)
		}
		if v := x.labels["com.docker.compose.config-hash"]; v != "" {
			at["compose settings"] = shortID(v)
		}
		if x.State == "running" { // a stopped one doesn't list its ports
			at["layout"] = clip(x.layout, 1500)
			up = append(up, x)
		}
		is = append(is, item{Key: scope + ":" + x.Name, Scope: scope, Name: x.Name + " on " + d.host.Name, Attrs: at, Partial: x.State != "running"})
	}
	host := item{Key: scope, Scope: scope, Name: "Docker host " + d.host.Name, Attrs: map[string]string{}, Partial: true}
	if info, err := d.info(ctx); err == nil {
		host.Attrs, host.Partial = map[string]string{"docker version": fmt.Sprint(info["docker_version"]), "os": fmt.Sprint(info["os"])}, false
	}
	is = append(is, host)
	c.items(scope, is)
	each(up[:min(len(up), 200)], 6, func(x containerSummary) {
		var st struct {
			Memory struct {
				Usage int64            `json:"usage"`
				Limit int64            `json:"limit"`
				Stats map[string]int64 `json:"stats"`
			} `json:"memory_stats"`
		}
		if _, err := d.do(ctx, "GET", "/containers/"+url.PathEscape(x.Name)+"/stats?stream=false&one-shot=true", &st); err != nil {
			return
		}
		used := st.Memory.Usage - st.Memory.Stats["inactive_file"]
		c.sample("memory", scope+":"+x.Name+":memory", x.Name+" on "+d.host.Name, used, st.Memory.Limit)
	})
}

// composeTemp is the name compose gives a container while replacing it.
var composeTemp = regexp.MustCompile(`^[0-9a-f]{12}_`)

func shortID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	return id[:min(len(id), 12)]
}

// guestKeys are a guest's settings worth noticing a change in. Not the
// description or cloud-init values, which can be private.
var guestKeys = regexp.MustCompile(`^(cores|sockets|cpu|memory|balloon|swap|onboot|bios|machine|boot|agent|hostpci\d+|usb\d+|net\d+|scsi\d+|virtio\d+|sata\d+|ide\d+|efidisk\d+|rootfs|mp\d+)$`)

func (p *proxmox) collect(ctx context.Context, c *collector) {
	if _, ns, err := p.nodes(ctx); err == nil {
		for _, n := range ns {
			c.sample("memory", "proxmox:node:"+n.Node+":memory", "node "+n.Node, n.Mem, n.MaxMem)
		}
	}
	if ss, err := p.storage(ctx); err == nil {
		for _, s := range ss {
			name, key := s.Storage+" on "+s.Node, s.Node+"/"+s.Storage
			if s.Shared == 1 {
				name, key = "shared storage "+s.Storage, s.Storage
			}
			c.sample("disk", "proxmox:storage:"+key, name, s.Disk, s.MaxDisk)
		}
	}
	gs, err := p.guests(ctx)
	if err != nil {
		return
	}
	var mu sync.Mutex
	var is []item
	each(gs, 4, func(g pveGuest) {
		if strings.HasPrefix(g.Name, drillName) {
			return
		}
		key := fmt.Sprintf("proxmox:guest:%d", g.VMID)
		label := fmt.Sprintf("guest %d (%s)", g.VMID, g.Name)
		if g.Status == "running" {
			c.sample("memory", key+":memory", label, g.Mem, g.MaxMem)
		}
		if g.Type == "lxc" {
			c.sample("disk", key+":disk", label+"'s root disk", g.Disk, g.MaxDisk)
		}
		at := map[string]string{"name": g.Name, "node": g.Node}
		cfg, err := p.guestConfig(ctx, fmt.Sprintf("/nodes/%s/%s/%d", url.PathEscape(g.Node), g.Type, g.VMID))
		if err == nil {
			for k, v := range cfg {
				if guestKeys.MatchString(k) {
					at[k] = clip(fmt.Sprint(v), 300)
				}
			}
		}
		mu.Lock()
		is = append(is, item{Key: key, Scope: "proxmox", Name: label, Attrs: at, Partial: err != nil})
		mu.Unlock()
	})
	var v struct {
		Version string `json:"version"`
	}
	pve := item{Key: "proxmox", Scope: "proxmox", Name: "Proxmox VE", Attrs: map[string]string{}, Partial: true}
	if err := p.do(ctx, "GET", "/version", &v); err == nil {
		pve.Attrs["version"], pve.Partial = v.Version, false
	}
	is = append(is, pve)
	c.items("proxmox", is)
}

func (n *truenas) collect(ctx context.Context, c *collector) {
	if ps, err := n.pools(ctx); err == nil {
		for _, p := range ps {
			c.sample("disk", "truenas:pool:"+p.Name, "pool "+p.Name, p.Allocated, p.Size)
		}
	}
	as, err := n.apps(ctx)
	if err != nil {
		return
	}
	var is []item
	for _, a := range as {
		is = append(is, item{Key: "truenas:app:" + a.Name, Scope: "truenas", Name: "TrueNAS app " + a.Name, Attrs: map[string]string{"version": a.HumanVersion}})
	}
	nas := item{Key: "truenas", Scope: "truenas", Name: "TrueNAS", Attrs: map[string]string{}, Partial: true}
	if sys, err := n.system(ctx); err == nil {
		nas.Attrs["version"], nas.Partial = fmt.Sprint(sys["version"]), false
	}
	is = append(is, nas)
	c.items("truenas", is)
}

func (p *portainer) collect(ctx context.Context, c *collector) {
	ss, err := p.stacks(ctx)
	if err != nil {
		return
	}
	var is []item
	for _, s := range ss {
		at := map[string]string{}
		if s.GitConfig != nil {
			at["git ref"] = s.GitConfig.ReferenceName
		}
		f, err := p.stackFile(ctx, s.ID)
		if err == nil {
			// The hash also notices a hidden value that changed; the values
			// that make it up are never sent.
			sum := sha256.Sum256([]byte(p.t.Secret + f))
			at["file hash"] = hex.EncodeToString(sum[:6])
			at["file"] = clip(redactCompose(f), 12<<10)
		}
		is = append(is, item{Key: fmt.Sprintf("portainer:stack:%d", s.ID), Scope: "portainer", Name: "stack " + s.Name, Attrs: at, Partial: err != nil})
	}
	c.items("portainer", is)
}

// compactJSON is asJSON without the indentation: nobody reads this one.
func compactJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

// jobWait is the longest a tool waits for a job: a tool call must end
// within a minute.
const jobWait = 45 * time.Second
