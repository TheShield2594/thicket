package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/theshield2594/thicket/internal/character"
	"github.com/theshield2594/thicket/internal/store"
)

// The lab watch: every few minutes, in code and without a model, it reads
// the homelab plugin and keeps the lab's history (store/lab.go): what
// broke and when it was over, what changed, how the disks fill. The
// issue trigger (triggers.go) still decides what the sprig looks into;
// this gives it a memory, tells people when something is over, warns
// before a disk is full, and pings a dead man's switch so that someone
// notices when Thicket itself is what went down.

const (
	labPlugin       = "homelab"
	labIssuesTool   = "homelab_issues"
	labSnapshotTool = "homelab_snapshot"

	labEvery     = 5 * time.Minute
	labFullEvery = 15 * time.Minute // numbers and setup, not only issues
	labFresh     = 20 * time.Minute // the history is up to date
	labFailures  = 3                // reads in a row that fail before saying so

	labFullSoon    = 14 // days: warn when a disk will be full sooner
	labTrendWindow = 60 * 24 * time.Hour
)

// LabSnapshot is what the plugin's homelab_snapshot returns.
type LabSnapshot struct {
	Issues  []store.LabIssue  `json:"issues"`
	Samples []store.LabSample `json:"samples"`
	Items   []store.LabItem   `json:"items"`
	Scopes  []string          `json:"scopes"`
	Jobs    []struct {
		ID       string    `json:"id"`
		State    string    `json:"state"`
		Summary  string    `json:"summary"`
		Steps    []string  `json:"steps"`
		Finished time.Time `json:"finished"`
		Told     bool      `json:"told"`
	} `json:"jobs"`
}

// labWatch is the watch's own state; a restart starts it over.
type labWatch struct {
	lastFull time.Time
	failures int
	said     bool // people were told the lab can't be read
}

// RunLab watches the lab until ctx ends.
func (e *Engine) RunLab(ctx context.Context) {
	var w labWatch
	t := time.NewTimer(time.Minute) // the plugin connects first
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e.labTick(ctx, &w)
			t.Reset(labEvery)
		}
	}
}

// LabWatch returns a function that does one round of the watch, for
// tests.
func (e *Engine) LabWatch() func(ctx context.Context) {
	w := &labWatch{}
	return func(ctx context.Context) { e.labTick(ctx, w) }
}

func (e *Engine) labTick(ctx context.Context, w *labWatch) {
	if e.MCP == nil || !e.managedPlugins(ctx)[labPlugin] || e.paused(ctx, "") != nil {
		return
	}
	full := e.now().Sub(w.lastFull) >= labFullEvery-time.Second
	snap, err := e.readLab(ctx, full)
	if ctx.Err() != nil {
		return
	}
	watchers := e.labWatchers(ctx)
	if err != nil {
		w.failures++
		e.Log.Warn("read the homelab", "err", err)
		// Only someone who asked for the watch misses it.
		if w.failures == labFailures && len(watchers) > 0 {
			w.said = true
			e.Notify(ctx, "lab-blind", 12*time.Hour, "error", "⚠️ I can't see your homelab right now, so I wouldn't notice if something broke: "+e.Secrets.Redact(shortErr(err)))
		}
		return
	}
	if w.said {
		for _, p := range watchers {
			e.labNotice(ctx, p, "✅ I can see your homelab again.", "the homelab is visible again")
		}
	}
	w.failures, w.said = 0, false

	over, err := e.DB.SyncIssues(ctx, snap.Issues, labUnknown(snap.Issues))
	if err != nil {
		e.Log.Error("keep homelab history", "err", err)
		return // not watching properly: no heartbeat either
	}
	e.labSeen.Store(e.now().Unix())
	e.labOver(ctx, watchers, over)
	e.labJobs(ctx, watchers, snap)
	if full {
		w.lastFull = e.now()
		if err := e.DB.AddLabSamples(ctx, snap.Samples); err != nil {
			e.Log.Error("keep homelab numbers", "err", err)
		}
		if err := e.DB.SyncLabItems(ctx, snap.Scopes, snap.Items, describeChange); err != nil {
			e.Log.Error("keep homelab changes", "err", err)
		}
		e.labForecast(ctx, watchers)
	}
	e.labHeartbeat(ctx)
}

func (e *Engine) readLab(ctx context.Context, full bool) (*LabSnapshot, error) {
	if !strings.HasPrefix(e.MCP.Status()[labPlugin], "connected") {
		return nil, errors.New("the homelab plugin isn't connected (is the thicket-homelab container running?)")
	}
	old := true
	for _, st := range e.MCP.Tools() {
		if st.Server == labPlugin && st.Tool.Name == labSnapshotTool {
			old = false
		}
	}
	if old {
		return nil, errors.New("the homelab plugin is older than Thicket: update its container too (docker compose pull, then docker compose up -d)")
	}
	args := json.RawMessage(`{}`)
	if full {
		args = json.RawMessage(`{"full":true}`)
	}
	cctx, cancel := context.WithTimeout(ctx, pollCallTimeout)
	defer cancel()
	res, err := e.MCP.CallReadOnly(cctx, labPlugin, labSnapshotTool, args)
	if err != nil {
		return nil, err
	}
	if res.IsError {
		return nil, errors.New(res.Text)
	}
	var s LabSnapshot
	if err := json.Unmarshal([]byte(res.Text), &s); err != nil {
		return nil, fmt.Errorf("the homelab plugin's answer couldn't be read: %w", err)
	}
	return &s, nil
}

// labUnknown says which issues a read couldn't check: those on something
// that is itself out of reach.
func labUnknown(issues []store.LabIssue) func(string) bool {
	var out []string
	for _, i := range issues {
		if what, ok := strings.CutPrefix(i.ID, "unreachable:"); ok {
			what = strings.ReplaceAll(what, " ", ":")
			out = append(out, what+":")
			if what == "portainer" { // it's how some Docker hosts are reached
				out = append(out, "docker:", "unreachable:docker")
			}
		}
	}
	return func(key string) bool {
		return slices.ContainsFunc(out, func(p string) bool { return strings.HasPrefix(key, p) })
	}
}

// --- who hears about it ---

type labPerson struct {
	user *store.User
	char *character.Character
}

// labWatchers is everyone with an issue watch: a trigger on the lab's
// issues.
func (e *Engine) labWatchers(ctx context.Context) []labPerson {
	trigs, err := e.DB.PollTriggers(ctx)
	if err != nil {
		return nil
	}
	var out []labPerson
	seen := map[int64]bool{}
	for _, tr := range trigs {
		if !isLabWatch(tr) {
			continue
		}
		j, err := e.DB.JobByID(ctx, tr.JobID)
		if err != nil || seen[j.UserID] {
			continue
		}
		u, err := e.DB.UserByID(ctx, j.UserID)
		c, ok := e.Chars.Get(j.Character)
		if err != nil || !ok || e.paused(ctx, c.ID) != nil {
			continue
		}
		seen[u.ID] = true
		out = append(out, labPerson{u, c})
	}
	return out
}

func isLabWatch(tr store.Trigger) bool { return tr.Server == labPlugin && tr.Tool == labIssuesTool }

// heldLab marks a held labNotice: FlushHeld keeps it out of the budget too.
const heldLab = "lab"

// labNotice sends a line that no model wrote. It waits for the end of
// quiet hours, but doesn't use up the day's messages: good news shouldn't
// cost the next alert its place.
func (e *Engine) labNotice(ctx context.Context, p labPerson, text, title string) {
	if e.quiet(p.char, p.user) {
		if _, err := e.DB.HoldMessage(ctx, store.HeldMessage{UserID: p.user.ID, Character: p.char.ID, Ref: heldLab, Title: title, Reason: store.HeldQuiet, Text: text, CreatedAt: e.now()}); err != nil {
			e.Log.Error("hold homelab notice", "err", err)
		}
		return
	}
	if err := e.sendNotice(ctx, p.user, p.char, text); err != nil {
		e.deadLetter(ctx, store.InboxItem{UserID: p.user.ID, Character: p.char.ID, Kind: store.InboxUndelivered, Ref: "lab", Title: "A homelab message couldn't be delivered", Detail: text})
	}
}

// labOver tells people that something they heard about is over.
func (e *Engine) labOver(ctx context.Context, to []labPerson, over []store.LabIncident) {
	var lines []string
	for _, i := range over {
		if !i.Notified {
			continue
		}
		if i.Severity != "critical" && e.fixedByUs(ctx, i) {
			continue // the report on it already said so
		}
		line := fmt.Sprintf("✅ Over after %s: %s", spanText(i.ClearedAt.Sub(i.OpenedAt)), i.Summary)
		if i.Flaps > 0 {
			line += fmt.Sprintf(" (it came back %s in between)", times(i.Flaps))
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return
	}
	if len(lines) > 12 {
		lines = append(lines[:12], fmt.Sprintf("…and %d more.", len(lines)-12))
	}
	for _, p := range to {
		e.labNotice(ctx, p, strings.Join(lines, "\n"), "what's fixed in the homelab")
	}
}

func (e *Engine) fixedByUs(ctx context.Context, i store.LabIncident) bool {
	same, err := e.DB.LabIncidents(ctx, i.Key, i.OpenedAt, 20)
	if err != nil {
		return false
	}
	for _, x := range same {
		if x.ID == i.ID {
			return slices.ContainsFunc(x.Notes, func(n store.LabNote) bool { return n.Kind == "action" })
		}
	}
	return false
}

func times(n int) string {
	switch n {
	case 1:
		return "once"
	case 2:
		return "twice"
	}
	return fmt.Sprintf("%d times", n)
}

// spanText is a length of time in words: "12 minutes", "3 hours".
func spanText(d time.Duration) string {
	unit := func(n int, name string) string {
		if n != 1 {
			name += "s"
		}
		return fmt.Sprintf("%d %s", n, name)
	}
	switch m := int(d.Round(time.Minute).Minutes()); {
	case m < 1:
		return "less than a minute"
	case m < 90:
		return unit(m, "minute")
	case m < 48*60:
		return unit((m+30)/60, "hour")
	default:
		return unit((m+12*60)/(24*60), "day")
	}
}

// labJobs keeps finished updates and restore drills, and says how one
// ended when the sprig that started it wasn't waiting any more. Bad ends
// are issues, so the issue watch reports those.
func (e *Engine) labJobs(ctx context.Context, to []labPerson, snap *LabSnapshot) {
	for _, j := range snap.Jobs {
		isNew, err := e.DB.AddLabJob(ctx, "job:"+j.ID, j.Summary, strings.Join(j.Steps, "\n"), j.Finished)
		if err != nil || !isNew || j.Told || j.State != "ok" {
			continue
		}
		for _, p := range to {
			e.labNotice(ctx, p, "✅ "+upperFirst(j.Summary)+".", "a finished homelab job")
		}
	}
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// labHeartbeat tells an outside service that the lab is being watched.
// Its silence is the alert.
func (e *Engine) labHeartbeat(ctx context.Context) {
	url := e.Settings.String(ctx, "homelab.heartbeat_url")
	if url == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	err := func() error {
		req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
		if err != nil {
			return errors.New("the address isn't valid")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			// The address is a secret of sorts: whoever has it can fake a
			// heartbeat. The error is kept without it.
			return errors.Unwrap(err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		if resp.StatusCode >= 300 {
			return errors.New("it answered " + resp.Status)
		}
		return nil
	}()
	if err == nil {
		return
	}
	if ok, _ := e.DB.ClaimNotice(ctx, "lab-heartbeat", 6*time.Hour); ok {
		e.logActivity(ctx, "warn", "system", "", 0, "couldn't reach homelab.heartbeat_url", err.Error())
	}
}

// --- alerts on issues (from triggers.go and proactive.go) ---

// labItems makes a poll of the lab's issues out of what the tool
// returned. Issues are told apart by id, not by content: a summary that
// moves ("91% full", "92% full") is the same problem. With the history
// up to date, the round is part of the key, so a problem that was called
// over and came back is new, and one that only blinked is not.
func (e *Engine) labItems(ctx context.Context, items []item) (issues map[string]store.LabIssue, incidents map[string]store.LabIncident) {
	issues = map[string]store.LabIssue{}
	var all []store.LabIssue
	for n, it := range items {
		var i store.LabIssue
		if json.Unmarshal([]byte(it.text), &i) != nil || i.ID == "" {
			continue
		}
		items[n].key = "id:" + i.ID
		issues[items[n].key] = i
		all = append(all, i)
	}
	if !e.labIsFresh() {
		return issues, nil
	}
	incs, err := e.DB.SeeIssues(ctx, all)
	if err != nil {
		e.Log.Error("keep homelab history", "err", err)
		return issues, nil
	}
	incidents = map[string]store.LabIncident{}
	for n, it := range items {
		i, ok := issues[it.key]
		if !ok {
			continue
		}
		inc := incs[i.ID]
		key := it.key + "~" + inc.Round()
		delete(issues, it.key)
		issues[key], incidents[key] = i, inc
		items[n].key = key
	}
	return issues, incidents
}

func (e *Engine) labIsFresh() bool {
	at := e.labSeen.Load()
	return at != 0 && e.now().Sub(time.Unix(at, 0)) < labFresh
}

// labKnown reports whether an issue was in an earlier poll. Keys from
// before the history existed, or while it was out of date, have no round
// ("id:X", or "id:X#hash" from older versions): those match any.
func labKnown(prev map[string]bool, key string) bool {
	if prev[key] {
		return true
	}
	bare, _, hasRound := cutLast(key, "~")
	if !hasRound {
		bare = key
	}
	for k := range prev {
		if k == bare || strings.HasPrefix(k, bare+"#h:") || !hasRound && strings.HasPrefix(k, bare+"~") {
			return true
		}
	}
	return false
}

func cutLast(s, sep string) (before, after string, ok bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}

// labStill lists the keys to keep remembering although the issue isn't in
// this poll: it hasn't been called over, so nobody was told it is, and
// its return is no news.
func (e *Engine) labStill(ctx context.Context, prev map[string]bool, items []item) []string {
	if !e.labIsFresh() {
		return nil
	}
	open, err := e.DB.OpenIncidents(ctx)
	if err != nil {
		return nil
	}
	here := map[string]bool{}
	for _, it := range items {
		here[it.key] = true
	}
	var out []string
	for _, i := range open {
		if k := "id:" + i.Key + "~" + i.Round(); prev[k] && !here[k] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// labRun describes a run on these issues.
func labRun(batch []item, issues map[string]store.LabIssue, incidents map[string]store.LabIncident) *store.LabRun {
	r := &store.LabRun{}
	var lines []string
	for _, it := range batch {
		i := issues[it.key]
		if inc := incidents[it.key]; inc.ID != 0 {
			r.Incidents = append(r.Incidents, inc.ID)
		}
		mark := "⚠️"
		if i.Critical() {
			r.Critical, mark = true, "🔴"
		}
		line := mark + " " + upperFirst(i.Summary)
		if len(i.Affects) > 0 {
			line += " (it took down " + strings.Join(i.Affects, ", ") + ")"
		}
		lines = append(lines, truncate(line, 400))
	}
	r.Alert = strings.Join(lines, "\n")
	return r
}

// labContext is what the history knows about new issues: how often they
// happened before, what was done then, and what changed lately.
func (e *Engine) labContext(ctx context.Context, batch []item, issues map[string]store.LabIssue, incidents map[string]store.LabIncident) string {
	if incidents == nil {
		return ""
	}
	var b strings.Builder
	now := e.now()
	for _, it := range batch {
		inc := incidents[it.key]
		if inc.Flaps > 0 {
			fmt.Fprintf(&b, "- %s: it was over and came back %s since %s\n", inc.Key, times(inc.Flaps), inc.OpenedAt.UTC().Format("2 Jan 15:04 UTC"))
		}
		past, err := e.DB.EarlierIncidents(ctx, inc.Key, inc.ID, now.Add(-30*24*time.Hour))
		if err != nil || len(past) == 0 {
			continue
		}
		last := past[0]
		fmt.Fprintf(&b, "- %s: happened %s before in the last 30 days, last on %s, for %s\n", inc.Key, times(len(past)), last.OpenedAt.UTC().Format("2 Jan 15:04 UTC"), spanText(last.ClearedAt.Sub(last.OpenedAt)))
		for _, n := range last.Notes[max(0, len(last.Notes)-3):] {
			fmt.Fprintf(&b, "  then (%s): %s\n", n.Kind, truncate(strings.ReplaceAll(n.Text, "\n", " "), 300))
		}
	}
	changes, err := e.DB.LabChanges(ctx, "", now.Add(-24*time.Hour), 100)
	if err == nil && len(changes) > 0 {
		// What changed on the thing itself comes first.
		about := func(c store.LabChange) bool {
			return slices.ContainsFunc(batch, func(it item) bool { return strings.HasPrefix(issues[it.key].ID, c.Key+":") })
		}
		slices.SortStableFunc(changes, func(a, b store.LabChange) int {
			switch {
			case about(a) == about(b):
				return 0
			case about(a):
				return -1
			}
			return 1
		})
		b.WriteString("What changed in the lab in the last 24 hours (a change just before a problem is often its cause):\n")
		for _, c := range changes[:min(len(changes), 8)] {
			fmt.Fprintf(&b, "- %s, %s: %s\n", c.At.UTC().Format("2 Jan 15:04 UTC"), c.Kind, truncate(c.Summary, 300))
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return "From the lab's history:\n" + b.String()
}

// labUrgent: this may go out at any hour.
func (e *Engine) labUrgent(ctx context.Context, r *store.LabRun) bool {
	return r != nil && r.Critical && e.Settings.Bool(ctx, "homelab.critical_anytime")
}

// deliverJob sends a job's result. A critical homelab problem goes out at
// once; everything else passes the gate (gate.go).
func (e *Engine) deliverJob(ctx context.Context, u *store.User, c *character.Character, j store.Job, text string) error {
	if j.Lab != nil {
		_ = e.DB.AddLabNote(ctx, j.Lab.Incidents, "report", text)
	}
	var err error
	if e.labUrgent(ctx, j.Lab) {
		err = e.sendToUser(ctx, u, c, text+e.mustReach(ctx, c, u, "something critical in your homelab needs you"))
	} else {
		_, err = e.deliverProactive(ctx, u, c, text, fmt.Sprintf("job:%d", j.ID), fmt.Sprintf("job “%s”", j.Name))
	}
	if err == nil && j.Lab != nil { // an all-clear only follows news that got through
		_ = e.DB.MarkIncidentsNotified(context.WithoutCancel(ctx), j.Lab.Incidents)
	}
	return err
}

// labAlert reports issues in plain words, for when no model can look into
// them: the lab is still watched at the spend cap.
func (e *Engine) labAlert(ctx context.Context, u *store.User, c *character.Character, j store.Job, why string) {
	text := j.Lab.Alert + "\n_(" + why + ".)_"
	e.logActivity(ctx, "warn", "job", c.ID, u.ID, fmt.Sprintf("job #%d %q sent a plain alert: %s", j.ID, j.Name, why), j.Lab.Alert)
	j.Lab.Alert = ""
	if err := e.deliverJob(ctx, u, c, j, text); err != nil {
		e.Log.Error("send homelab alert", "err", err)
		e.deadLetter(ctx, store.InboxItem{UserID: u.ID, Character: c.ID, Kind: store.InboxUndelivered, Ref: fmt.Sprintf("job:%d", j.ID),
			Title: "A homelab alert couldn't be delivered", Detail: text})
	}
}
