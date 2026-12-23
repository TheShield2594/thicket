package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// proxmox talks to the Proxmox VE API with an API token. One address is
// enough for a whole cluster: the cluster endpoints cover every node.
type proxmox struct {
	t      *apiTarget
	client *http.Client
}

func newProxmox(t *apiTarget) *proxmox { return &proxmox{t: t, client: httpClient(t.TLS)} }

func (p *proxmox) do(ctx context.Context, method, path string, out any) error {
	return p.doBody(ctx, method, path, nil, out)
}

// doBody is do with form values as the body.
func (p *proxmox) doBody(ctx context.Context, method, path string, form url.Values, out any) error {
	var body io.Reader
	if len(form) > 0 {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, p.t.URL+"/api2/json"+path, body)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("Authorization", "PVEAPIToken="+p.t.Secret)
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("proxmox: %w", scrubErr(err))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return errors.New("proxmox refused the API token (401): check HOMELAB_PROXMOX_TOKEN is user@realm!tokenid=secret")
	case resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("proxmox: the API token isn't allowed to %s %s (403): give it the PVEAuditor role (and PVEVMUser for start/stop; docs/homelab.md lists what restore drills need)", method, path)
	case resp.StatusCode >= 300:
		return fmt.Errorf("proxmox: %s for %s", resp.Status, path)
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(b, &env); err != nil {
		return fmt.Errorf("proxmox: unexpected answer: %v", err)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(env.Data, out)
}

type pveNode struct {
	Node   string  `json:"node"`
	Status string  `json:"status"`
	CPU    float64 `json:"cpu"`
	MaxCPU int     `json:"maxcpu"`
	Mem    int64   `json:"mem"`
	MaxMem int64   `json:"maxmem"`
	Uptime int64   `json:"uptime"`
}

func (p *proxmox) nodes(ctx context.Context) ([]map[string]any, []pveNode, error) {
	var ns []pveNode
	if err := p.do(ctx, "GET", "/nodes", &ns); err != nil {
		return nil, nil, err
	}
	sort.Slice(ns, func(i, j int) bool { return ns[i].Node < ns[j].Node })
	out := make([]map[string]any, 0, len(ns))
	for _, n := range ns {
		m := map[string]any{"node": n.Node, "status": n.Status}
		if n.Status == "online" {
			m["cpu_percent"] = round1(n.CPU * 100)
			m["cpus"] = n.MaxCPU
			m["memory_percent"] = pct(n.Mem, n.MaxMem)
			m["memory_gb"] = round1(float64(n.MaxMem) / (1 << 30))
			m["uptime"] = (time.Duration(n.Uptime) * time.Second).String()
		}
		out = append(out, m)
	}
	return out, ns, nil
}

type pveGuest struct {
	ID       string  `json:"id"` // qemu/100
	VMID     int     `json:"vmid"`
	Name     string  `json:"name"`
	Node     string  `json:"node"`
	Type     string  `json:"type"` // qemu or lxc
	Status   string  `json:"status"`
	CPU      float64 `json:"cpu"`
	Mem      int64   `json:"mem"`
	MaxMem   int64   `json:"maxmem"`
	Disk     int64   `json:"disk"`
	MaxDisk  int64   `json:"maxdisk"`
	Uptime   int64   `json:"uptime"`
	Template int     `json:"template"`
	Tags     string  `json:"tags"`
}

func (p *proxmox) guests(ctx context.Context) ([]pveGuest, error) {
	var gs []pveGuest
	if err := p.do(ctx, "GET", "/cluster/resources?type=vm", &gs); err != nil {
		return nil, err
	}
	out := gs[:0]
	for _, g := range gs {
		if g.Template == 0 {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].VMID < out[j].VMID })
	return out, nil
}

func guestView(g pveGuest) map[string]any {
	m := map[string]any{"vmid": g.VMID, "name": g.Name, "node": g.Node, "type": g.Type, "status": g.Status}
	if g.Status == "running" {
		m["cpu_percent"] = round1(g.CPU * 100)
		m["memory_percent"] = pct(g.Mem, g.MaxMem)
		m["uptime"] = (time.Duration(g.Uptime) * time.Second).String()
	}
	if g.Type == "lxc" && g.MaxDisk > 0 {
		m["disk_percent"] = pct(g.Disk, g.MaxDisk)
	}
	if g.Tags != "" {
		m["tags"] = g.Tags
	}
	return m
}

// onboot reports whether a stopped guest is meant to start with its node,
// which makes it being stopped worth a look.
func (p *proxmox) onboot(ctx context.Context, g pveGuest) bool {
	var cfg struct {
		Onboot any `json:"onboot"`
	}
	if err := p.do(ctx, "GET", fmt.Sprintf("/nodes/%s/%s/%d/config", url.PathEscape(g.Node), g.Type, g.VMID), &cfg); err != nil {
		return false
	}
	return fmt.Sprint(cfg.Onboot) == "1"
}

type pveStorage struct {
	Storage string `json:"storage"`
	Node    string `json:"node"`
	Status  string `json:"status"`
	Disk    int64  `json:"disk"`
	MaxDisk int64  `json:"maxdisk"`
	Shared  int    `json:"shared"`
	Content string `json:"content"`
}

// storage lists each storage once (a shared one appears on every node).
func (p *proxmox) storage(ctx context.Context) ([]pveStorage, error) {
	var ss []pveStorage
	if err := p.do(ctx, "GET", "/cluster/resources?type=storage", &ss); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := ss[:0]
	for _, s := range ss {
		key := s.Node + "/" + s.Storage
		if s.Shared == 1 {
			key = "shared/" + s.Storage
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Node+out[i].Storage < out[j].Node+out[j].Storage })
	return out, nil
}

func storageView(s pveStorage) map[string]any {
	m := map[string]any{"storage": s.Storage, "node": s.Node, "status": s.Status, "content": s.Content}
	if s.Shared == 1 {
		m["node"] = "shared"
	}
	if s.MaxDisk > 0 {
		m["used_percent"] = pct(s.Disk, s.MaxDisk)
		m["size_gb"] = round1(float64(s.MaxDisk) / (1 << 30))
		m["free_gb"] = round1(float64(s.MaxDisk-s.Disk) / (1 << 30))
	}
	return m
}

type pveTask struct {
	UPID      string `json:"upid"`
	Node      string `json:"node"`
	Type      string `json:"type"`
	ID        string `json:"id"`
	User      string `json:"user"`
	Status    string `json:"status"`
	StartTime int64  `json:"starttime"`
	EndTime   int64  `json:"endtime"`
}

// failedTasks are finished tasks (backups, replication, migrations) that
// didn't end OK within the window.
func (p *proxmox) failedTasks(ctx context.Context, within time.Duration) ([]pveTask, error) {
	var ts []pveTask
	if err := p.do(ctx, "GET", "/cluster/tasks", &ts); err != nil {
		return nil, err
	}
	cut := time.Now().Add(-within).Unix()
	var out []pveTask
	for _, t := range ts {
		if t.EndTime == 0 || t.EndTime < cut || t.Status == "" || t.Status == "OK" || strings.HasPrefix(t.Status, "WARNINGS") {
			continue
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EndTime > out[j].EndTime })
	return out, nil
}

func taskView(t pveTask) map[string]any {
	return map[string]any{"node": t.Node, "type": t.Type, "target": t.ID, "user": t.User, "status": clip(t.Status, 300),
		"ended": time.Unix(t.EndTime, 0).UTC().Format(time.RFC3339)}
}

var nodeNameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]{0,62}$`)

// guestAction starts, shuts down, reboots or stops a VM or container,
// found by its id or name.
func (p *proxmox) guestAction(ctx context.Context, ref, action string) (pveGuest, error) {
	switch action {
	case "start", "shutdown", "reboot", "stop":
	default:
		return pveGuest{}, errors.New("action must be start, shutdown, reboot or stop")
	}
	g, err := p.findGuest(ctx, ref)
	if err != nil {
		return g, err
	}
	if !nodeNameRE.MatchString(g.Node) || (g.Type != "qemu" && g.Type != "lxc") {
		return g, errors.New("proxmox returned an unexpected node or guest type")
	}
	return g, p.do(ctx, "POST", fmt.Sprintf("/nodes/%s/%s/%d/status/%s", g.Node, g.Type, g.VMID, action), nil)
}

func (p *proxmox) findGuest(ctx context.Context, ref string) (pveGuest, error) {
	ref = strings.TrimSpace(ref)
	gs, err := p.guests(ctx)
	if err != nil {
		return pveGuest{}, err
	}
	var match []pveGuest
	for _, g := range gs {
		if fmt.Sprint(g.VMID) == ref || strings.EqualFold(g.Name, ref) {
			match = append(match, g)
		}
	}
	switch len(match) {
	case 0:
		return pveGuest{}, fmt.Errorf("no VM or container %q on this Proxmox", ref)
	case 1:
		return match[0], nil
	}
	return pveGuest{}, fmt.Errorf("%q matches more than one guest: use its vmid", ref)
}

func pct(used, total int64) float64 {
	if total <= 0 {
		return 0
	}
	return round1(float64(used) * 100 / float64(total))
}
