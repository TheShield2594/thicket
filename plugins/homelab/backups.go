package main

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// Backups that didn't happen. A failed backup shows up as a failed task;
// one that was switched off, or whose schedule stopped firing, leaves no
// trace at all. So the backup jobs are compared with what actually ran.

type pveBackupJob struct {
	ID       string `json:"id"`
	Enabled  any    `json:"enabled"` // absent means on
	Schedule string `json:"schedule"`
	All      any    `json:"all"`
	VMID     string `json:"vmid"`
	Pool     string `json:"pool"`
	Exclude  string `json:"exclude"`
	Node     string `json:"node"`
	Storage  string `json:"storage"`
	Comment  string `json:"comment"`
}

func (j pveBackupJob) on() bool { return j.Enabled == nil || fmt.Sprint(j.Enabled) != "0" }

func (j pveBackupJob) covers() string {
	switch {
	case fmt.Sprint(j.All) == "1" && j.Exclude != "":
		return "all guests except " + j.Exclude
	case fmt.Sprint(j.All) == "1":
		return "all guests"
	case j.Pool != "":
		return "pool " + j.Pool
	}
	return "guests " + j.VMID
}

func (p *proxmox) backupJobs(ctx context.Context) ([]pveBackupJob, error) {
	var js []pveBackupJob
	err := p.do(ctx, "GET", "/cluster/backup", &js)
	sort.Slice(js, func(a, b int) bool { return js[a].ID < js[b].ID })
	return js, err
}

// scheduleGap is the longest time between two runs of a schedule, from
// Proxmox's own reading of it.
func (p *proxmox) scheduleGap(ctx context.Context, schedule string) (time.Duration, error) {
	var runs []struct {
		Timestamp int64 `json:"timestamp"`
	}
	if err := p.do(ctx, "GET", "/cluster/jobs/schedule-analyze?iterations=10&schedule="+url.QueryEscape(schedule), &runs); err != nil {
		return 0, err
	}
	var gap int64
	for i := 1; i < len(runs); i++ {
		gap = max(gap, runs[i].Timestamp-runs[i-1].Timestamp)
	}
	if gap <= 0 {
		return 0, fmt.Errorf("proxmox: the schedule %q doesn't repeat", schedule)
	}
	return time.Duration(gap) * time.Second, nil
}

// backupRuns is the backup tasks that started on a node since a time.
func (p *proxmox) backupRuns(ctx context.Context, node string, since time.Time) ([]pveTask, error) {
	if !nodeNameRE.MatchString(node) {
		return nil, fmt.Errorf("proxmox: %q isn't a node name", node)
	}
	var ts []pveTask
	err := p.do(ctx, "GET", fmt.Sprintf("/nodes/%s/tasks?typefilter=vzdump&limit=500&since=%d", node, since.Unix()), &ts)
	return ts, err
}

// backupGrace is how late a backup may start (a node that was busy or
// rebooting) before it counts as missed.
const backupGrace = 6 * time.Hour

// missedBackups is an issue for each job that is off, or on but without
// any backup run in the time its schedule allows. Proxmox doesn't record
// which job a run belonged to, so with several jobs one that stopped can
// hide behind another on the same nodes. unknown is the issues it couldn't
// check: a missing permission isn't a missed backup, nor one that ran.
func (p *proxmox) missedBackups(ctx context.Context, nodes []pveNode) (out []issue, unknown map[string]bool, err error) {
	js, err := p.backupJobs(ctx)
	if err != nil {
		return nil, nil, err
	}
	unknown = map[string]bool{}
	for _, j := range js {
		name := "backup job " + j.ID + " (" + j.covers() + ")"
		if !j.on() {
			out = append(out, issue{ID: "proxmox:backup:" + j.ID + ":disabled", Source: "proxmox", Severity: "warning", target: "proxmox:backup:" + j.ID,
				Summary: "Proxmox " + name + " is switched off", Hint: "switch it on in Datacenter → Backup, or add this id to HOMELAB_IGNORE if that's on purpose"})
			continue
		}
		if j.Schedule == "" {
			continue
		}
		gap, err := p.scheduleGap(ctx, j.Schedule)
		missed := "proxmox:backup:" + j.ID + ":missed"
		if err != nil {
			unknown[missed] = true
			continue
		}
		ran, checked, unread := false, false, false
		for _, n := range nodes {
			if n.Status != "online" || j.Node != "" && j.Node != n.Node {
				continue
			}
			ts, err := p.backupRuns(ctx, n.Node, time.Now().Add(-gap-backupGrace))
			if err != nil {
				unread = true
				continue
			}
			checked = true
			ran = ran || len(ts) > 0
		}
		switch {
		case ran:
		case unread || !checked:
			unknown[missed] = true
		default:
			out = append(out, issue{ID: missed, Source: "proxmox", Severity: "warning", target: "proxmox:backup:" + j.ID,
				Summary: "Proxmox " + name + " hasn't run when it should have (schedule: " + j.Schedule + ")", Hint: "check that pvescheduler runs on the node, and the node's clock"})
		}
	}
	return out, unknown, nil
}

// backupCache keeps the last answer for a while: backups change by the
// hour, not by the minute.
type backupCache struct {
	mu sync.Mutex
	at time.Time
	is []issue
}

const backupCacheFor = 15 * time.Minute

func (l *lab) backupIssues(ctx context.Context, nodes []pveNode) []issue {
	c := &l.backups
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.at.IsZero() && time.Since(c.at) < backupCacheFor {
		return c.is
	}
	is, unknown, err := l.proxmox.missedBackups(ctx, nodes)
	if err != nil {
		return c.is // the last good answer
	}
	for _, i := range c.is {
		if unknown[i.ID] {
			is = append(is, i)
		}
	}
	c.at, c.is = time.Now(), is
	return is
}

type pveBackup struct {
	VolID string `json:"volid"`
	VMID  any    `json:"vmid"`
	CTime int64  `json:"ctime"`
	Size  int64  `json:"size"`

	storage string
}

// backupsOf lists a guest's backup files, newest first, on every storage
// its node can read. Proxmox shows them only to a token with
// Datastore.AllocateSpace on the storage and VM.Backup on the guest.
func (p *proxmox) backupsOf(ctx context.Context, g pveGuest) ([]pveBackup, error) {
	var ss []struct {
		Storage string `json:"storage"`
		Content string `json:"content"`
		Active  any    `json:"active"`
	}
	if err := p.do(ctx, "GET", "/nodes/"+url.PathEscape(g.Node)+"/storage?content=backup", &ss); err != nil {
		return nil, err
	}
	var out []pveBackup
	var firstErr error
	for _, s := range ss {
		if !strings.Contains(s.Content, "backup") {
			continue
		}
		var bs []pveBackup
		if err := p.do(ctx, "GET", fmt.Sprintf("/nodes/%s/storage/%s/content?content=backup&vmid=%d", url.PathEscape(g.Node), url.PathEscape(s.Storage), g.VMID), &bs); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, b := range bs {
			if fmt.Sprint(b.VMID) == fmt.Sprint(g.VMID) {
				b.storage = s.Storage
				out = append(out, b)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CTime > out[j].CTime })
	if len(out) == 0 {
		return nil, firstErr
	}
	return out, nil
}

// lastBackup is when a guest was last backed up, from its backup files or
// else a finished task of its own.
func (p *proxmox) lastBackup(ctx context.Context, g pveGuest) (time.Time, bool) {
	if bs, err := p.backupsOf(ctx, g); err == nil && len(bs) > 0 {
		return time.Unix(bs[0].CTime, 0), true
	}
	ts, err := p.backupRuns(ctx, g.Node, time.Now().Add(-14*24*time.Hour))
	if err != nil {
		return time.Time{}, false
	}
	var last int64
	for _, t := range ts {
		if t.ID == fmt.Sprint(g.VMID) && t.Status == "OK" {
			last = max(last, t.EndTime)
		}
	}
	return time.Unix(last, 0), last > 0
}

// backupReport is the proxmox_backups tool: the jobs, the guests no job
// covers, and the latest runs.
func (p *proxmox) backupReport(ctx context.Context) (map[string]any, error) {
	js, err := p.backupJobs(ctx)
	if err != nil {
		return nil, err
	}
	jobs := []map[string]any{}
	for _, j := range js {
		m := map[string]any{"id": j.ID, "on": j.on(), "schedule": j.Schedule, "covers": j.covers(), "storage": j.Storage}
		if j.Node != "" {
			m["node"] = j.Node
		}
		if j.Comment != "" {
			m["comment"] = clip(j.Comment, 200)
		}
		jobs = append(jobs, m)
	}
	out := map[string]any{"jobs": jobs}
	var bare []struct {
		VMID int    `json:"vmid"`
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if err := p.do(ctx, "GET", "/cluster/backup-info/not-backed-up", &bare); err == nil {
		out["guests_no_job_covers"] = bare
	}
	_, nodes, err := p.nodes(ctx)
	if err != nil {
		return nil, err
	}
	runs := []map[string]any{}
	for _, n := range nodes {
		if n.Status != "online" {
			continue
		}
		ts, err := p.backupRuns(ctx, n.Node, time.Now().Add(-14*24*time.Hour))
		if err != nil {
			continue
		}
		sort.Slice(ts, func(i, j int) bool { return ts[i].StartTime > ts[j].StartTime })
		for _, t := range ts[:min(len(ts), 10)] {
			m := map[string]any{"node": n.Node, "started": time.Unix(t.StartTime, 0).UTC().Format(time.RFC3339), "status": clip(t.Status, 200)}
			if t.ID != "" {
				m["guest"] = t.ID
			}
			if t.EndTime == 0 {
				m["status"] = "running"
			}
			runs = append(runs, m)
		}
	}
	out["recent_runs"] = runs
	return out, nil
}
