package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/theshield2594/thicket/internal/agent"
	"github.com/theshield2594/thicket/internal/store"
)

// fakeLab is a homelab plugin with a lab that can be broken.
type fakeLab struct {
	mu     sync.Mutex
	issues []store.LabIssue
	snap   agent.LabSnapshot
	broken bool
}

func (f *fakeLab) set(is ...store.LabIssue) { f.mu.Lock(); f.issues = is; f.mu.Unlock() }

func (f *fakeLab) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     *int   `json:"id"`
		Method string `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	b, _ := io.ReadAll(r.Body)
	json.Unmarshal(b, &req)
	if req.ID == nil {
		w.WriteHeader(202)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	answer := func(v any) {
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *req.ID, "result": v})
	}
	switch req.Method {
	case "initialize":
		answer(map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}})
	case "tools/list":
		var ts []any
		for _, n := range []string{"homelab_issues", "homelab_snapshot"} {
			ts = append(ts, map[string]any{"name": n, "inputSchema": map[string]any{"type": "object"}, "annotations": map[string]any{"readOnlyHint": true}})
		}
		answer(map[string]any{"tools": ts})
	case "tools/call":
		s := f.snap
		s.Issues = append([]store.LabIssue{}, f.issues...)
		var out any = s
		if req.Params.Name == "homelab_issues" {
			out = s.Issues
		}
		text, _ := json.Marshal(out)
		answer(map[string]any{"isError": f.broken, "content": []any{map[string]any{"type": "text", "text": string(text)}}})
	}
}

type labFixture struct {
	*App
	t     *testing.T
	fc    *fakeChannel
	fm    *fakeModel
	lab   *fakeLab
	ctx   context.Context
	now   time.Time
	job   store.Job
	watch func(context.Context)
}

func newLabFixture(t *testing.T) *labFixture {
	t.Helper()
	a, fc, fm, ctx := setup(t)
	f := &labFixture{App: a, t: t, fc: fc, fm: fm, lab: &fakeLab{}, ctx: ctx}
	a.Engine.HandleIncoming(ctx, dm("hi"))
	a.Engine.HandleIncoming(ctx, dm("sk-or-v1-"+strings.Repeat("ab12", 16)))
	srv := httptest.NewServer(f.lab)
	t.Cleanup(srv.Close)
	if err := a.Secrets.Put(ctx, "homelab_token", "lab-token-0123456789"); err != nil {
		t.Fatal(err)
	}
	s := store.MCPServer{Name: "homelab", Transport: "http", Target: srv.URL, Enabled: true, Headers: map[string]string{"Authorization": "Bearer {{secret:homelab_token}}"}}
	if err := a.DB.PutMCPServer(ctx, s); err != nil {
		t.Fatal(err)
	}
	if _, err := a.MCP.Connect(ctx, s); err != nil {
		t.Fatal(err)
	}
	owner, _ := a.DB.UserByExternal(ctx, "discord", "owner")
	j, err := a.DB.CreateJob(ctx, store.Job{UserID: owner.ID, Character: "juniper", Name: "Issue watch", Prompt: "Look into it.", Kind: store.JobWebhook})
	if err != nil {
		t.Fatal(err)
	}
	f.job = *j
	if err := a.DB.PutTrigger(ctx, store.Trigger{JobID: j.ID, Source: store.TriggerMCP, Server: "homelab", Tool: "homelab_issues", Args: "{}", EveryMin: 5}); err != nil {
		t.Fatal(err)
	}
	// Noon tomorrow, for an owner on UTC: outside quiet hours.
	f.now = time.Now().UTC().Truncate(24 * time.Hour).Add(36 * time.Hour)
	clock := func() time.Time { return f.now }
	a.Engine.Now, a.Scheduler.Now = clock, clock
	a.DB.SetClock(clock)
	f.watch = a.Engine.LabWatch()
	f.round() // nothing is wrong yet
	fc.take()
	return f
}

// round is five minutes: the watch, then the trigger. It returns what the
// owner was sent.
func (f *labFixture) round() string {
	f.now = f.now.Add(5*time.Minute + time.Second)
	f.watch(f.ctx)
	f.Engine.PollTriggers(f.ctx)
	f.Scheduler.Wait()
	return sentText(f.fc.take())
}

func (f *labFixture) runs() int {
	r, _ := f.DB.JobRuns(f.ctx, f.job.ID, 50)
	return len(r)
}

var nas = store.LabIssue{ID: "unreachable:truenas", Source: "truenas", Severity: "critical", Summary: "the NAS can't be reached", Affects: []string{"jellyfin"}}

func full(percent int) store.LabIssue {
	return store.LabIssue{ID: "proxmox:storage:n1:local:warning", Source: "proxmox", Severity: "warning", Summary: fmt.Sprintf("local is %d%% full", percent)}
}

func TestLabIncidentStory(t *testing.T) {
	f := newLabFixture(t)
	f.lab.set(nas)
	if out := f.round(); f.runs() != 1 || out == "" {
		t.Fatalf("%d runs, sent %q", f.runs(), out)
	}
	// It blinks: no second run, no all-clear.
	f.lab.set()
	out := f.round()
	f.lab.set(nas)
	if out += f.round(); f.runs() != 1 || out != "" {
		t.Fatalf("a blink: %d runs, %q", f.runs(), out)
	}
	// It's over.
	f.lab.set()
	if out := f.round() + f.round(); !strings.Contains(out, "Over after 15 minutes: the NAS can't be reached") {
		t.Fatalf("no all-clear: %q", out)
	}
	// Back after the all-clear: that's news, and the run hears the history.
	f.lab.set(nas)
	f.round()
	if f.runs() != 2 {
		t.Fatalf("it came back: %d runs", f.runs())
	}
	f.fm.mu.Lock()
	defer f.fm.mu.Unlock()
	var task string
	for _, r := range f.fm.reqs {
		for _, m := range r.Messages {
			if strings.Contains(m.Content, "[Trigger job") {
				task = m.Content
			}
		}
	}
	if !strings.Contains(task, "came back once") {
		t.Errorf("the run isn't told it came back: %s", task)
	}
	is, _ := f.DB.LabIncidents(f.ctx, "", f.now.Add(-time.Hour), 5)
	if len(is) != 1 || len(is[0].Notes) == 0 || is[0].Notes[0].Kind != "report" {
		t.Errorf("history: %+v", is)
	}
}

// All-clear and return can both fall between two polls of the trigger.
func TestLabReturnIsNeverSwallowed(t *testing.T) {
	f := newLabFixture(t)
	f.lab.set(nas)
	f.round()
	f.lab.set()
	for range 2 {
		f.now = f.now.Add(5 * time.Minute)
		f.watch(f.ctx) // the trigger doesn't look meanwhile
	}
	if out := sentText(f.fc.take()); !strings.Contains(out, "Over after") {
		t.Fatalf("%q", out)
	}
	f.lab.set(nas)
	f.round()
	if f.runs() != 2 {
		t.Errorf("%d runs: an outage after the all-clear went unreported", f.runs())
	}
}

func TestLabSameProblemFiresOnce(t *testing.T) {
	f := newLabFixture(t)
	for p := 86; p < 90; p++ {
		f.lab.set(full(p))
		f.round()
	}
	if f.runs() != 1 {
		t.Errorf("%d runs for one filling disk", f.runs())
	}
}

func TestLabUpgradeDoesNotRefire(t *testing.T) {
	f := newLabFixture(t)
	f.lab.set(nas)
	if err := f.DB.SavePoll(f.ctx, f.job.ID, []string{"id:" + nas.ID + "#h:0123456789abcdef"}, ""); err != nil {
		t.Fatal(err)
	}
	f.round()
	f.round()
	if f.runs() != 0 {
		t.Error("an issue known before the update fired again")
	}
}

func TestLabAlertsAtTheSpendCap(t *testing.T) {
	f := newLabFixture(t)
	if err := f.Settings.Set(f.ctx, "budget.daily_usd", "0.0001"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.DB.DB().Exec("UPDATE usage SET at = ?, cost_usd = 1", f.now.Unix()); err != nil {
		t.Fatal(err)
	}
	if f.Engine.Budget.HeartbeatPause(f.ctx, "juniper") == "" {
		t.Fatal("the fixture isn't at the spend cap")
	}
	f.fc.take()
	calls := f.fm.calls
	f.lab.set(nas)
	out := f.round()
	if !strings.Contains(out, "The NAS can't be reached") || !strings.Contains(out, "jellyfin") || !strings.Contains(out, "couldn't look into it") {
		t.Fatalf("no plain alert: %q", out)
	}
	if out := f.round(); strings.Contains(out, "NAS") {
		t.Errorf("said twice: %q", out)
	}
	if f.fm.calls != calls {
		t.Error("the model was called past the cap")
	}
}

func TestLabQuietHours(t *testing.T) {
	f := newLabFixture(t)
	f.now = f.now.Truncate(24 * time.Hour).Add(47 * time.Hour) // 23:00
	f.round()
	f.lab.set(full(90))
	if out := f.round(); out != "" {
		t.Errorf("a warning at night: %q", out)
	}
	f.lab.set(full(90), nas)
	if out := f.round(); !strings.Contains(out, "critical in your homelab") {
		t.Errorf("a critical problem waited: %q", out)
	}
	f.lab.set(full(90))
	if out := f.round() + f.round(); out != "" {
		t.Errorf("the all-clear can wait for the morning: %q", out)
	}
	held, _ := f.DB.HeldMessages(f.ctx, 0, "")
	var texts string
	for _, h := range held {
		texts += h.Text
	}
	if !strings.Contains(texts, "Over after") {
		t.Errorf("held: %+v", held)
	}
	// In the morning it goes out, even with the day's messages used up.
	u, _ := f.DB.UserByExternal(f.ctx, "discord", "owner")
	night := f.now
	f.now = f.now.Truncate(24 * time.Hour).Add(36 * time.Hour)
	for range 50 {
		f.DB.RecordProactive(f.ctx, u.ID, "juniper", f.now)
	}
	f.Engine.FlushHeld(f.ctx)
	if out := sentText(f.fc.take()); !strings.Contains(out, "Over after") {
		t.Errorf("the held all-clear: %q", out)
	}
	f.now = night
	// Switched off, critical ones wait too.
	f.Settings.Set(f.ctx, "homelab.critical_anytime", "false")
	other := nas
	other.ID, other.Summary = "proxmox:node:n1:offline", "n1 is offline"
	f.lab.set(full(90), other)
	if out := f.round(); out != "" {
		t.Errorf("%q", out)
	}
}

func TestLabUnreachableHidesNothing(t *testing.T) {
	f := newLabFixture(t)
	pool := store.LabIssue{ID: "truenas:pool:tank:DEGRADED", Severity: "critical", Summary: "tank is degraded"}
	f.lab.set(pool)
	f.round()
	f.lab.set(nas)
	out := f.round() + f.round() + f.round()
	if strings.Contains(out, "Over") {
		t.Errorf("a pool nobody can see isn't fixed: %q", out)
	}
	f.lab.set(pool)
	runs := f.runs()
	f.round()
	if f.runs() != runs {
		t.Error("the pool was reported again although nothing changed")
	}
}

func TestLabHeartbeat(t *testing.T) {
	f := newLabFixture(t)
	var beats atomic.Int32
	hc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { beats.Add(1) }))
	defer hc.Close()
	f.Settings.Set(f.ctx, "homelab.heartbeat_url", hc.URL+"/ping/x")
	f.round()
	if beats.Load() != 1 {
		t.Fatalf("%d beats", beats.Load())
	}
	f.lab.mu.Lock()
	f.lab.broken = true
	f.lab.mu.Unlock()
	out := f.round() + f.round() + f.round() + f.round()
	if beats.Load() != 1 {
		t.Error("a heartbeat although the lab can't be read")
	}
	if strings.Count(out, "can't see your homelab") != 1 {
		t.Errorf("want one warning: %q", out)
	}
	f.lab.mu.Lock()
	f.lab.broken = false
	f.lab.mu.Unlock()
	if out := f.round(); beats.Load() != 2 || !strings.Contains(out, "see your homelab again") {
		t.Errorf("%d beats, %q", beats.Load(), out)
	}
}

func TestLabForecastAndChanges(t *testing.T) {
	f := newLabFixture(t)
	const gb = 1 << 30
	set := func(used float64, version string) {
		f.lab.mu.Lock()
		defer f.lab.mu.Unlock()
		f.lab.snap.Samples = []store.LabSample{
			{Metric: "proxmox:storage:n1/local", Label: "local on n1", Kind: "disk", Used: used * gb, Total: 100 * gb},
			{Metric: "truenas:pool:tank", Label: "pool tank", Kind: "disk", Used: 50 * gb, Total: 100 * gb}}
		f.lab.snap.Scopes = []string{"docker:h"}
		f.lab.snap.Items = []store.LabItem{{Key: "docker:h:web", Scope: "docker:h", Name: "web on h", Attrs: map[string]string{"version": version}}}
	}
	var out string
	for day := range 6 {
		set(60+3*float64(day), "1.0")
		f.now = f.now.Add(24*time.Hour - 5*time.Minute - time.Second)
		out += f.round()
	}
	if strings.Count(out, "Local on n1 is") != 1 || !strings.Contains(out, "3.0 GB a day") || strings.Contains(out, "tank") {
		t.Errorf("forecast: %q", out)
	}
	set(75, "2.0")
	f.now = f.now.Add(15 * time.Minute)
	f.round()
	h, err := f.Engine.LabHistory(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Changes) != 1 || h.Changes[0].Summary != "web on h: version 1.0 → 2.0" {
		t.Errorf("changes: %+v", h.Changes)
	}
	if len(h.Trends) != 2 || h.Trends[0].DaysToFull < 7 || h.Trends[0].DaysToFull > 10 || h.Trends[1].DaysToFull != 0 {
		t.Errorf("trends: %+v", h.Trends)
	}
}

// The history holds stack files and what the bot reported.
func TestLabHistoryIsForAdmins(t *testing.T) {
	f := newLabFixture(t)
	f.lab.set(nas)
	f.round()
	srv := httptest.NewServer(f.Web.Handler())
	defer srv.Close()
	w := signIn(t, f.App, f.ctx, srv.URL)
	if code, out := w.do("GET", "/api/lab/history", nil, false); code != 200 || !strings.Contains(fmt.Sprint(out), "the NAS can't be reached") {
		t.Fatalf("owner: %d %v", code, out)
	}
	if _, err := f.DB.DB().Exec("UPDATE users SET role = 'member'"); err != nil {
		t.Fatal(err)
	}
	if code, out := w.do("GET", "/api/lab/history", nil, false); code != 200 || len(out) != 0 {
		t.Fatalf("member: %d %v", code, out)
	}
}
