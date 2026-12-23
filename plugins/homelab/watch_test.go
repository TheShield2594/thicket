package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRestartLoop(t *testing.T) {
	now := time.Now()
	r := newRestartTracker()
	r.now = func() time.Time { return now }
	// Dies every 8 minutes; each check happens to find it running.
	for i := range 5 {
		r.observe("a", 40+i)
		now = now.Add(8 * time.Minute)
	}
	if !r.inLoop("a") {
		t.Fatal("a slow crash loop was missed")
	}
	// It stops restarting: over within the hour.
	now = now.Add(loopQuiet)
	if r.inLoop("a") {
		t.Error("still a loop half an hour after the last restart")
	}
	// Old restarts alone aren't a loop.
	r.observe("b", 200)
	if r.inLoop("b") {
		t.Error("a high count on the first look isn't a loop")
	}
	// Started by hand: Docker resets the count, and so do we.
	r.restarting("c")
	r.observe("c", 9)
	r.restarting("c")
	if !r.inLoop("c") {
		t.Error("Docker's restarting state is a loop")
	}
	r.observe("c", 0)
	if r.inLoop("c") {
		t.Error("a fresh start should clear it")
	}
}

func TestRestartLoopIsAnIssue(t *testing.T) {
	count := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/containers/json" {
			fmt.Fprint(w, `[{"Names":["/api"],"Image":"x","State":"running","Status":"Up 2 minutes","Labels":{}},{"Names":["/old"],"Image":"x","State":"running","Status":"Up 3 weeks","Labels":{}}]`)
			return
		}
		if r.URL.Path != "/containers/api/json" {
			t.Errorf("only a container that started lately needs a look: %s", r.URL.Path)
		}
		fmt.Fprintf(w, `{"RestartCount":%d}`, count)
	}))
	defer srv.Close()
	l := newLab(&config{Docker: []dockerHost{{"h", srv.URL}}, WarnPercent: 85}, nil)
	if is := l.issues(t.Context()); len(is) != 0 {
		t.Fatalf("%+v", is)
	}
	count = 3
	is := l.issues(t.Context())
	if len(is) != 1 || is[0].ID != "docker:h:api:restarting" || is[0].Severity != "critical" {
		t.Fatalf("%+v", is)
	}
}

func TestRootCause(t *testing.T) {
	g, err := parseDepends("docker:media=truenas, check:jellyfin=docker:media:jellyfin")
	if err != nil {
		t.Fatal(err)
	}
	is := correlate([]issue{
		{ID: "unreachable:truenas", target: "truenas", down: true, Summary: "nas"},
		{ID: "docker:media:jellyfin:exited:1", target: "docker:media:jellyfin", down: true, Summary: "jellyfin"},
		{ID: "check:jellyfin:down", target: "check:jellyfin", down: true, Summary: "site"},
		{ID: "docker:other:web:unhealthy", target: "docker:other:web", Summary: "web"},
	}, g)
	r := roots(is)
	if len(r) != 2 || r[0].ID != "unreachable:truenas" || r[1].ID != "docker:other:web:unhealthy" {
		t.Fatalf("roots: %+v", r)
	}
	if fmt.Sprint(r[0].Affects) != "[jellyfin site]" {
		t.Errorf("affects: %v", r[0].Affects)
	}
	// Not down (a full pool) explains nothing; a loop in the map ends.
	g.add("truenas", "docker:media")
	is = correlate([]issue{{ID: "a", target: "truenas"}, {ID: "b", target: "docker:media:x", down: true}}, g)
	if len(roots(is)) != 2 {
		t.Errorf("%+v", is)
	}
	if _, err := parseDepends("jellyfin=nas"); err == nil {
		t.Error("a target without a kind was accepted")
	}
}

func TestLoopKeepsOneIssue(t *testing.T) {
	g, _ := parseDepends("check:a=check:b, check:b=check:a, check:c=check:a")
	is := correlate([]issue{
		{ID: "check:b:down", target: "check:b", down: true, Severity: "warning"},
		{ID: "check:a:down", target: "check:a", down: true, Severity: "warning"},
		{ID: "check:c:down", target: "check:c", down: true, Severity: "critical"},
	}, g)
	r := roots(is)
	if len(r) != 1 || r[0].ID != "check:a:down" || len(r[0].Affects) != 2 {
		t.Fatalf("%+v", is)
	}
	if r[0].Severity != "critical" {
		t.Error("a root is as bad as what it took down")
	}
}

func TestHostRunsOnGuest(t *testing.T) {
	var posts []string
	srv := httptest.NewServer(fakeProxmox(t, &posts))
	defer srv.Close()
	l := newLab(&config{Docker: []dockerHost{{"opnsense", "http://127.0.0.1:1"}}, Proxmox: &apiTarget{URL: srv.URL, Secret: pveToken}, WarnPercent: 85}, nil)
	l.retryAfter = 0
	for _, i := range l.issues(t.Context()) {
		if strings.HasPrefix(i.ID, "unreachable:docker") {
			t.Error("the Docker host is down because its VM is: one alert, not two")
		}
		if i.ID == "proxmox:guest:101:stopped" && len(i.Affects) != 1 {
			t.Errorf("the VM should list its Docker host: %+v", i)
		}
	}
}

func TestIgnore(t *testing.T) {
	ps := splitList("proxmox:backup:*:disabled, docker:nas:web:unhealthy")
	for id, want := range map[string]bool{"proxmox:backup:job-1/x:disabled": true, "proxmox:backup:j:missed": false, "docker:nas:web:unhealthy": true, "docker:nas:web:dead": false} {
		if ignored(id, ps) != want {
			t.Errorf("%s: want %v", id, want)
		}
	}
}

func TestMissedBackups(t *testing.T) {
	now := time.Now()
	runs := map[string]string{"n1": "[]", "n2": "[]"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data := func(s string) { fmt.Fprintf(w, `{"data":%s}`, s) }
		switch p := strings.TrimPrefix(r.URL.Path, "/api2/json"); p {
		case "/cluster/backup":
			data(`[{"id":"daily","schedule":"02:00","all":1},{"id":"off","schedule":"sun","enabled":0,"vmid":"100"},{"id":"on-n2","enabled":1,"schedule":"03:00","node":"n2","vmid":"101"}]`)
		case "/cluster/jobs/schedule-analyze":
			d := int64(86400)
			data(fmt.Sprintf(`[{"timestamp":%d},{"timestamp":%d}]`, now.Unix(), now.Unix()+d))
		case "/nodes/n1/tasks", "/nodes/n2/tasks":
			if runs[strings.Split(p, "/")[2]] == "403" {
				w.WriteHeader(403)
				return
			}
			data(runs[strings.Split(p, "/")[2]])
		default:
			t.Errorf("unexpected %s", p)
		}
	}))
	defer srv.Close()
	p := newProxmox(&apiTarget{URL: srv.URL, Secret: "x"})
	nodes := []pveNode{{Node: "n1", Status: "online"}, {Node: "n2", Status: "online"}}
	ids := func() string {
		is, _, err := p.missedBackups(t.Context(), nodes)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, i := range is {
			out = append(out, strings.TrimPrefix(i.ID, "proxmox:backup:"))
		}
		return strings.Join(out, " ")
	}
	if got := ids(); got != "daily:missed off:disabled on-n2:missed" {
		t.Errorf("nothing ran: %s", got)
	}
	runs["n1"] = `[{"upid":"U","starttime":1}]`
	if got := ids(); got != "off:disabled on-n2:missed" {
		t.Errorf("only n1 ran: %s", got)
	}
	runs["n1"], runs["n2"] = "403", "403"
	if got := ids(); got != "off:disabled" {
		t.Errorf("a missing permission isn't a missed backup: %s", got)
	}
	// A warning stays while it can't be checked.
	l := newLab(&config{Proxmox: &apiTarget{URL: srv.URL, Secret: "x"}}, nil)
	runs["n1"], runs["n2"] = "[]", "[]"
	if is := l.backupIssues(t.Context(), nodes); len(is) != 3 {
		t.Fatalf("%+v", is)
	}
	runs["n1"], runs["n2"] = "403", "403"
	l.backups.at = now.Add(-time.Hour)
	if is := l.backupIssues(t.Context(), nodes); len(is) != 3 {
		t.Errorf("a failed read ended a warning: %+v", is)
	}
}

func TestChecks(t *testing.T) {
	code := 200
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }))
	defer site.Close()
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer secure.Close()
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	cs, err := parseChecks("site=" + site.URL + ", tls=" + secure.URL + ", tlsok=" + strings.Replace(secure.URL, "https", "https+insecure", 1) + ", port=tcp://" + ln.Addr().String() + ", shut=tcp://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	l := newLab(&config{Checks: cs}, nil)
	l.retryAfter = 0
	got := func() string {
		var ids []string
		for _, i := range l.issues(t.Context()) {
			ids = append(ids, i.ID)
		}
		return strings.Join(ids, " ")
	}
	if g := got(); g != "check:shut:down check:tls:down" {
		t.Errorf("%s", g)
	}
	code = 401
	if strings.Contains(got(), "check:site") {
		t.Error("a login page means it's up")
	}
	code = 502
	if !strings.Contains(got(), "check:site:down") {
		t.Error("a 502 means it's down")
	}
	for _, bad := range []string{"https://x", "a=ftp://x", "a=tcp://x", "a=dns://1.1.1.1", "a=http://x a=http://y"} {
		if _, err := parseChecks(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestSnapshot(t *testing.T) {
	h := newHarness(t, false)
	out, isErr := h.call("homelab_snapshot", map[string]any{"full": true})
	if isErr {
		t.Fatal(out)
	}
	if strings.Contains(out, "hunter2") || strings.Contains(out, "s3cret") {
		t.Fatal("the snapshot holds a secret")
	}
	var s snapshot
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatal(err)
	}
	metrics, keys := map[string]sample{}, map[string]item{}
	for _, m := range s.Samples {
		metrics[m.Metric] = m
	}
	for _, i := range s.Items {
		keys[i.Key] = i
	}
	if m := metrics["docker:nas:web:memory"]; m.Used != 200 || m.Total != 1000 {
		t.Errorf("container memory should leave out the page cache: %+v", m)
	}
	for _, m := range []string{"proxmox:storage:pve1/local-lvm", "proxmox:guest:200:disk", "truenas:pool:tank"} {
		if metrics[m].Total == 0 {
			t.Errorf("no sample for %s", m)
		}
	}
	for _, k := range []string{"docker:nas:web", "proxmox:guest:100", "portainer:stack:7", "truenas:app:immich", "proxmox"} {
		if keys[k].Attrs == nil {
			t.Errorf("no item %s", k)
		}
	}
	if fmt.Sprint(len(s.Scopes)) != "5" {
		t.Errorf("scopes: %v", s.Scopes)
	}
}

// Slow containers cost the numbers, not the whole snapshot.
func TestSnapshotEndsInTime(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/containers/json":
			fmt.Fprint(w, `[{"Names":["/web"],"Image":"a:1","ImageID":"sha256:x","State":"running","Status":"Up 3 days (unhealthy)"}]`)
		case strings.HasSuffix(r.URL.Path, "/stats"):
			<-r.Context().Done()
		default:
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	l := newLab(&config{Docker: []dockerHost{{"h", srv.URL}}}, nil)
	l.snapshotFor = 3 * time.Second
	start := time.Now()
	s := l.snapshot(t.Context(), true)
	if time.Since(start) > 10*time.Second || len(s.Issues) != 1 || len(s.Scopes) != 1 {
		t.Fatalf("%s: %+v", time.Since(start), s)
	}
	// Its /info failed: the host is still there, only unread.
	if n := len(s.Items); n != 2 || s.Items[1].Key != "docker:h" || !s.Items[1].Partial {
		t.Errorf("%+v", s.Items)
	}
}

func TestReasonIsSteady(t *testing.T) {
	a := reason(fmt.Errorf("read tcp 10.0.0.2:41234->10.0.0.9:2375: read: connection reset by peer"))
	b := reason(fmt.Errorf("read tcp 10.0.0.2:55555->10.0.0.9:2375: read: connection reset by peer"))
	if a != b {
		t.Errorf("%q and %q", a, b)
	}
}
