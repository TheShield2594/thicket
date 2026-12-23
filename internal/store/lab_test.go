package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func labStore(t *testing.T) (*Store, *time.Time) {
	t.Helper()
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	s.SetClock(func() time.Time { return now })
	return s, &now
}

func nothing(string) bool { return false }

func TestIncidentLife(t *testing.T) {
	s, now := labStore(t)
	ctx := t.Context()
	web := []LabIssue{{ID: "docker:h:web_1:down", Severity: "critical", Summary: "web is down"}}
	sync := func(is []LabIssue, unknown func(string) bool) []LabIncident {
		t.Helper()
		*now = now.Add(5 * time.Minute)
		over, err := s.SyncIssues(ctx, is, unknown)
		if err != nil {
			t.Fatal(err)
		}
		return over
	}
	sync(web, nothing)
	first, _ := s.OpenIncidents(ctx)
	id := first[web[0].ID].ID
	s.MarkIncidentsNotified(ctx, []int64{id})
	s.AddLabNote(ctx, []int64{id}, "action", "restarted it")
	// A blink isn't the end.
	if len(sync(nil, nothing)) != 0 || len(sync(web, nothing)) != 0 {
		t.Fatal("one read without it called it over")
	}
	// Nor is not being able to look.
	for range 3 {
		if len(sync(nil, func(string) bool { return true })) != 0 {
			t.Fatal("over while its host was out of reach")
		}
	}
	sync(nil, nothing)
	gone := *now
	over := sync(nil, nothing)
	if len(over) != 1 || !over[0].Notified || !over[0].ClearedAt.Equal(gone) {
		t.Fatalf("%+v", over)
	}
	// Back soon: the same incident, a new round, and nobody knows yet.
	sync(web, nothing)
	open, _ := s.OpenIncidents(ctx)
	if i := open[web[0].ID]; i.ID != id || i.Flaps != 1 || i.Notified || i.Round() == over[0].Round() {
		t.Fatalf("%+v", i)
	}
	sync(nil, nothing)
	sync(nil, nothing)
	// Back much later: a new one, and the old one is remembered.
	*now = now.Add(3 * time.Hour)
	sync(web, nothing)
	open, _ = s.OpenIncidents(ctx)
	if open[web[0].ID].ID == id {
		t.Fatal("hours later it's another incident")
	}
	past, err := s.EarlierIncidents(ctx, web[0].ID, open[web[0].ID].ID, now.Add(-24*time.Hour))
	if err != nil || len(past) != 1 || len(past[0].Notes) != 1 {
		t.Fatalf("%+v %v", past, err)
	}
	// "_" is a letter here, not a wildcard.
	if is, _ := s.LabIncidents(ctx, "web_1", now.Add(-24*time.Hour), 10); len(is) != 2 {
		t.Errorf("%+v", is)
	}
	if is, _ := s.LabIncidents(ctx, "web_:", now.Add(-24*time.Hour), 10); len(is) != 0 {
		t.Errorf("%+v", is)
	}
}

func TestLabItems(t *testing.T) {
	s, now := labStore(t)
	ctx := t.Context()
	describe := func(old, now LabItem) (string, string) {
		if old.Attrs["v"] != now.Attrs["v"] || old.Attrs["ports"] != now.Attrs["ports"] {
			return now.Name + " " + old.Attrs["v"] + "→" + now.Attrs["v"], ""
		}
		return "", ""
	}
	it := func(key, v string) LabItem {
		return LabItem{Key: key, Scope: "docker:h", Name: key, Attrs: map[string]string{"v": v, "ports": "80"}}
	}
	sync := func(scopes []string, is ...LabItem) string {
		t.Helper()
		*now = now.Add(time.Minute)
		if err := s.SyncLabItems(ctx, scopes, is, describe); err != nil {
			t.Fatal(err)
		}
		cs, _ := s.LabChanges(ctx, "", *now, 10)
		out := ""
		for _, c := range cs {
			out += c.Kind + ":" + c.Summary + ";"
		}
		return out
	}
	h := []string{"docker:h"}
	if got := sync(h, it("a", "1"), it("b", "1")); got != "" {
		t.Errorf("the first read is the baseline: %s", got)
	}
	if got := sync(h, it("a", "2"), it("b", "1"), it("c", "1")); got != "added:c is new;changed:a 1→2;" {
		t.Errorf("%s", got)
	}
	stopped := LabItem{Key: "a", Scope: "docker:h", Name: "a", Attrs: map[string]string{"v": "2"}, Partial: true}
	if got := sync(h, stopped, it("b", "1"), it("c", "1")); got != "" {
		t.Errorf("what wasn't read hasn't changed: %s", got)
	}
	if got := sync(nil); got != "" {
		t.Errorf("a scope that wasn't read: %s", got)
	}
	if got := sync(h, it("a", "2"), it("b", "1")); got != "" {
		t.Errorf("gone once can be a restart: %s", got)
	}
	if got := sync(h, it("a", "2"), it("b", "1")); got != "removed:c is gone;" {
		t.Errorf("%s", got)
	}
	// Empty is a baseline too.
	p := []string{"portainer"}
	stack := LabItem{Key: "s", Scope: "portainer", Name: "s", Attrs: map[string]string{}, Partial: true}
	if got := sync(p); got != "" {
		t.Error(got)
	}
	if got := sync(p, stack); got != "added:s is new;" {
		t.Errorf("the first stack: %s", got)
	}
	// Its file couldn't be read yet: reading it later changes nothing.
	stack.Attrs, stack.Partial = map[string]string{"v": "1"}, false
	if got := sync(p, stack); got != "" {
		t.Error(got)
	}
	stack.Attrs = map[string]string{"v": "2"}
	if got := sync(p, stack); got != "changed:s 1→2;" {
		t.Error(got)
	}
	for i, want := range []bool{true, false} {
		if isNew, err := s.AddLabJob(ctx, "job:1", "done", "", *now); err != nil || isNew != want {
			t.Errorf("%d: %v %v", i, isNew, err)
		}
	}
}

func TestPruneLab(t *testing.T) {
	s, now := labStore(t)
	ctx := t.Context()
	start := *now
	for h := range 24 * 20 {
		*now = start.Add(time.Duration(h) * time.Hour)
		if err := s.AddLabSamples(ctx, []LabSample{{Metric: "m", Kind: "disk", Used: float64(h), Total: 1000}}); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := s.LabDaily(ctx, start.Add(-time.Hour))
	if err := s.PruneLab(ctx); err != nil {
		t.Fatal(err)
	}
	after, _ := s.LabDaily(ctx, start.Add(-time.Hour))
	if len(before["m"]) == 0 || len(before["m"]) != len(after["m"]) {
		t.Fatalf("days before %d, after %d", len(before["m"]), len(after["m"]))
	}
	for i := range before["m"] {
		if before["m"][i] != after["m"][i] {
			t.Errorf("day %d changed", i)
		}
	}
	var n int
	s.DB().QueryRow("SELECT COUNT(*) FROM lab_samples").Scan(&n)
	if n < 14*24 || n > 16*24 {
		t.Errorf("%d samples left", n)
	}
}
