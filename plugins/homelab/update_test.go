package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// engine is a small Docker Engine with one container, "app", and one
// image tag that can be pulled.
type engine struct {
	mu       sync.Mutex
	byID     map[string]map[string]any // id -> container
	names    map[string]string         // name -> id
	log      []string
	created  map[string]any
	newDies  bool // the new image's container exits
	moved    bool // the tag moves just before the container is created
	lost     bool // the answer to the create gets lost
	stuck    bool // the new container can't be deleted
	noStart  bool // the new container can't even start
	oldStays bool // the old container can't start again
	noMeta   bool // the registry doesn't give the new image's settings
	pulled   bool
	image    string
	digest   string
	extra    string // another container in the list
}

func mustJSON(s string) map[string]any {
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		panic(err)
	}
	return m
}

func (e *engine) find(ref string) (string, map[string]any) {
	if id, ok := e.names[ref]; ok {
		ref = id
	}
	return ref, e.byID[ref]
}

func (e *engine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	defer e.mu.Unlock()
	write := func(v any) { json.NewEncoder(w).Encode(v) }
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.URL.Path == "/version":
		fmt.Fprint(w, `{"ApiVersion":"1.47"}`)
	case r.URL.Path == "/containers/json":
		fmt.Fprintf(w, `[{"Names":["/app"],"Image":%q,"ImageID":"sha256:old","State":"running","Status":"Up 3 days","HostConfig":{"NetworkMode":"site"}}%s]`, e.image, e.extra)
	case r.URL.Path == "/images/create":
		e.log = append(e.log, "pull "+r.URL.Query().Get("tag"))
		e.pulled = true
		fmt.Fprint(w, `{"status":"Pulling"}`+"\n"+`{"status":"Done"}`)
	case parts[0] == "images":
		if strings.Contains(r.URL.Path, "sha256:old") || !e.pulled {
			write(mustJSON(`{"Id":"sha256:old","Created":"2026-01-01T00:00:00Z","Os":"linux","Architecture":"amd64","RepoDigests":["x@sha256:aaa"],
			 "Config":{"Env":["PATH=/bin","APP_VERSION=1"],"Cmd":["run"],"Entrypoint":["/init"],"Labels":{"org.opencontainers.image.version":"1.0"},"WorkingDir":"/app"}}`))
			return
		}
		write(map[string]any{"Id": "sha256:new", "RepoDigests": []string{"x@" + e.digest}, "Config": map[string]any{}})
	case r.URL.Path == "/containers/create":
		json.NewDecoder(r.Body).Decode(&e.created)
		name := r.URL.Query().Get("name")
		if e.names[name] != "" {
			http.Error(w, `{"message":"name in use"}`, 409)
			return
		}
		e.names[name] = "newid"
		e.byID["newid"] = map[string]any{"Id": "newid", "Name": "/" + name, "Image": map[bool]string{false: "sha256:new", true: "sha256:newer"}[e.moved], "RestartCount": 0, "Config": e.created, "State": map[string]any{"Running": false, "Status": "created"}}
		e.log = append(e.log, "create "+name)
		if e.lost {
			w.WriteHeader(502)
			return
		}
		write(map[string]string{"Id": "newid"})
	case r.Method == "DELETE":
		id, c := e.find(parts[1])
		if e.stuck {
			http.Error(w, `{"message":"device busy"}`, 500)
			return
		}
		delete(e.names, strings.TrimPrefix(c["Name"].(string), "/"))
		delete(e.byID, id)
		e.log = append(e.log, "delete "+id)
	default:
		id, c := e.find(parts[1])
		if c == nil {
			http.Error(w, `{"message":"no such container"}`, 404)
			return
		}
		switch parts[2] {
		case "json":
			write(c)
		case "logs":
			fmt.Fprint(w, "panic: bad migration\n")
		case "stop":
			c["State"] = map[string]any{"Running": false}
			e.log = append(e.log, "stop "+id)
		case "rename":
			if e.names[r.URL.Query().Get("name")] != "" {
				http.Error(w, `{"message":"name in use"}`, 409)
				return
			}
			delete(e.names, strings.TrimPrefix(c["Name"].(string), "/"))
			c["Name"] = "/" + r.URL.Query().Get("name")
			e.names[r.URL.Query().Get("name")] = id
		case "start":
			e.log = append(e.log, "start "+id)
			if id == "newid" && e.noStart || id != "newid" && e.oldStays {
				http.Error(w, `{"message":"port is already allocated"}`, 500)
				return
			}
			c["State"] = map[string]any{"Running": id != "newid" || !e.newDies, "ExitCode": 1}
		}
	}
}

const digestNew = "sha256:bbb"

func updateLab(t *testing.T) (*lab, *engine) {
	t.Helper()
	var regHost string
	var e *engine
	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			fmt.Fprint(w, `{"token":"anon"}`)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/repos/") {
			fmt.Fprint(w, `[{"tag_name":"v2.0","body":"Breaking: config moved","published_at":"2026-02-01T00:00:00Z"},{"tag_name":"v0.9","body":"old","published_at":"2025-02-01T00:00:00Z"}]`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer anon" {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="http://%s/token",service="reg",scope="repository:me/app:pull"`, regHost))
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/v2/me/app/manifests/1", "/v2/me/app/manifests/" + digestNew:
			w.Header().Set("Docker-Content-Digest", digestNew)
			fmt.Fprint(w, `{"manifests":[{"digest":"sha256:arm","platform":{"os":"linux","architecture":"arm64"}},{"digest":"sha256:amd","platform":{"os":"linux","architecture":"amd64"}}]}`)
		case "/v2/me/app/manifests/sha256:amd":
			fmt.Fprint(w, `{"config":{"digest":"sha256:cfg"}}`)
		case "/v2/me/app/blobs/sha256:cfg":
			e.mu.Lock()
			defer e.mu.Unlock()
			if e.noMeta {
				w.WriteHeader(500)
				return
			}
			fmt.Fprint(w, `{"created":"2026-02-01T00:00:00Z","config":{"Labels":{"org.opencontainers.image.version":"2.0","org.opencontainers.image.source":"https://github.com/me/app"}}}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(reg.Close)
	regHost = strings.TrimPrefix(reg.URL, "http://")
	e = &engine{image: regHost + "/me/app:1", digest: digestNew, names: map[string]string{"app": "oldid0123456789"}}
	e.byID = map[string]map[string]any{"oldid0123456789": mustJSON(`{"Id":"oldid0123456789","Name":"/app","Image":"sha256:old","RestartCount":0,"State":{"Running":true},
	 "Config":{"Image":"` + e.image + `","Hostname":"oldid0123456","Env":["PATH=/bin","APP_VERSION=1","SECRET=s"],"Cmd":["run"],"Entrypoint":["/init"],"WorkingDir":"/app",
	  "Labels":{"org.opencontainers.image.version":"1.0","com.docker.compose.project":"site"}},
	 "HostConfig":{"NetworkMode":"site","Binds":["/srv/app:/config:rw"],"Memory":9007199254740993,"RestartPolicy":{"Name":"always"}},
	 "Mounts":[{"Type":"bind","Source":"/srv/app","Destination":"/config","RW":true},{"Type":"volume","Name":"anon1","Destination":"/data","RW":true}],
	 "NetworkSettings":{"Networks":{"site":{"Aliases":["app","oldid0123456"],"IPAMConfig":{"IPv4Address":"10.1.0.5"},"IPAddress":"10.1.0.5"}}}}`)}
	srv := httptest.NewServer(e)
	t.Cleanup(srv.Close)
	l := newLab(&config{Docker: []dockerHost{{"h", srv.URL}}}, nil)
	l.images.scheme, l.images.github = "http", reg.URL
	l.timing = updateTiming{poll: time.Millisecond, steady: 5 * time.Millisecond, healthy: 50 * time.Millisecond}
	return l, e
}

func runUpdate(t *testing.T, l *lab) job {
	t.Helper()
	j, err := l.startUpdate(t.Context(), l.docker[0], "app", digestNew, true)
	if err != nil {
		t.Fatal(err)
	}
	if j, err = l.jobs.wait(t.Context(), j.ID, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	return j
}

func TestUpdatePlan(t *testing.T) {
	l, _ := updateLab(t)
	av, un, _, err := l.updates(t.Context(), "")
	if err != nil || len(av) != 1 || av[0].Digest != digestNew || len(un) != 0 {
		t.Fatalf("%+v %+v %v", av, un, err)
	}
	p, err := l.updatePlan(t.Context(), l.docker[0], "app")
	if err != nil {
		t.Fatal(err)
	}
	out, _ := asJSON(p)
	for _, want := range []string{`"new_digest": "sha256:bbb"`, `"version": "1.0"`, `"version": "2.0"`, "Breaking: config moved", `"backup_is_recent": false`} {
		if !strings.Contains(out, want) {
			t.Errorf("plan lacks %s: %s", want, out)
		}
	}
	if strings.Contains(out, "v0.9") || strings.Contains(out, "SECRET") {
		t.Errorf("plan: %s", out)
	}

	l, e := updateLab(t)
	e.noMeta = true
	if p, err = l.updatePlan(t.Context(), l.docker[0], "app"); err != nil {
		t.Fatal(err)
	}
	if out, _ = asJSON(p); !strings.Contains(out, "without being listed") {
		t.Errorf("a plan that can't tell what changes must say so: %s", out)
	}
}

func TestUpdateKeepsSettingsAndData(t *testing.T) {
	l, e := updateLab(t)
	if _, err := l.startUpdate(t.Context(), l.docker[0], "app", digestNew, false); err == nil || !strings.Contains(err.Error(), "backup") {
		t.Fatalf("an update without a known backup must ask: %v", err)
	}
	if j := runUpdate(t, l); j.State != jobOK {
		t.Fatalf("%+v", j)
	}
	if got := strings.Join(e.log, ", "); got != "pull 1, stop oldid0123456789, create app, start newid, delete oldid0123456789" {
		t.Errorf("steps: %s", got)
	}
	b, _ := json.Marshal(e.created)
	body := string(b)
	for _, want := range []string{`"Env":["SECRET=s"]`, `"/srv/app:/config:rw","anon1:/data"`, `"IPv4Address":"10.1.0.5"`, `"Aliases":["app"]`, `"com.docker.compose.project":"site"`, `"Name":"always"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the new container lacks %s: %s", want, body)
		}
	}
	for _, not := range []string{"APP_VERSION", "Entrypoint", "Hostname", "image.version", "WorkingDir"} {
		if strings.Contains(body, not) {
			t.Errorf("%s belongs to the old image: %s", not, body)
		}
	}
}

// A setting read from Docker goes back exactly, large numbers included.
func TestRecreateKeepsBigNumbers(t *testing.T) {
	var c rawContainer
	if err := decodeNumbers([]byte(`{"Id":"x","HostConfig":{"Memory":9007199254740993}}`), &c); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(c.recreate(dockerImage{}, "a:1"))
	if !strings.Contains(string(b), "9007199254740993") {
		t.Error(string(b))
	}
}

func TestUpdateRollsBack(t *testing.T) {
	for name, breakIt := range map[string]func(*engine){
		"dies":        func(e *engine) { e.newDies = true },
		"can't start": func(e *engine) { e.noStart = true },
		"tag moved":   func(e *engine) { e.moved = true },
		"lost answer": func(e *engine) { e.lost = true },
	} {
		l, e := updateLab(t)
		breakIt(e)
		j := runUpdate(t, l)
		if j.State != jobRolledBack {
			t.Fatalf("%s: %+v", name, j)
		}
		id, c := e.find("app")
		if id != "oldid0123456789" || c["State"].(map[string]any)["Running"] != true || len(e.byID) != 1 {
			t.Errorf("%s: the old container should be back and running: %s %v", name, id, e.byID)
		}
		if is := l.jobs.issues(); len(is) != 1 || !strings.Contains(is[0].Summary, "back on the old image") {
			t.Errorf("%s: %+v", name, is)
		}
	}
}

func TestRollbackThatCantTakeTheNameBack(t *testing.T) {
	l, e := updateLab(t)
	e.newDies, e.stuck = true, true
	if j := runUpdate(t, l); j.State != jobFailed || !strings.Contains(j.Summary, "runs again") || !strings.Contains(j.Summary, "app-thicket-old") {
		t.Errorf("%+v", j)
	}

	l, e = updateLab(t)
	e.newDies, e.stuck, e.oldStays = true, true, true
	if j := runUpdate(t, l); j.State != jobFailed || !strings.Contains(j.Summary, "didn't start again") || !strings.Contains(j.Summary, "app-thicket-old") {
		t.Errorf("%+v", j)
	}
}

// An action and an update keep out of each other's way, whichever is first.
func TestActionHoldsTheHost(t *testing.T) {
	l, _ := updateLab(t)
	release, ok := l.jobs.hold("docker:h")
	if !ok {
		t.Fatal("nothing runs there")
	}
	if _, err := l.startUpdate(t.Context(), l.docker[0], "app", digestNew, true); err == nil {
		t.Error("an update started during an action")
	}
	release()
	if j := runUpdate(t, l); j.State != jobOK {
		t.Errorf("%+v", j)
	}
}

func TestChangedDefaults(t *testing.T) {
	c := rawContainer(mustJSON(`{"Config":{"Env":["PORT=8080","MINE=1","PATH=/bin"],"User":"","Cmd":["run"]}}`))
	old := mustJSON(`{"Env":["PORT=8080","MINE=0","PATH=/bin"],"Cmd":["run"],"ExposedPorts":{"8080/tcp":{}}}`)
	next := mustJSON(`{"Env":["PORT=9090","MINE=2","PATH=/bin"],"Cmd":["run"],"User":"app","ExposedPorts":{"9090/tcp":{}}}`)
	got := strings.Join(c.changedDefaults(old, next), "; ")
	if got != "User: nothing → app; PORT: 8080 → 9090; port 8080/tcp is no longer one the image names" {
		t.Error(got)
	}

	c = rawContainer(mustJSON(`{"Config":{"StopSignal":"SIGTERM","Healthcheck":{"Test":["CMD","a"]},"Entrypoint":["mine"],"Cmd":["run"],
		"Labels":{"role":"web","own":"1","org.opencontainers.image.version":"1"},"Env":["LONG=` + strings.Repeat("x", 200) + `a"]}}`))
	old = mustJSON(`{"StopSignal":"SIGTERM","Healthcheck":{"Test":["CMD","a"]},"Entrypoint":["run"],"Cmd":["run"],"Volumes":{"/data":{}},
		"Labels":{"role":"web","own":"0","org.opencontainers.image.version":"1"},"Env":["LONG=` + strings.Repeat("x", 200) + `a"]}`)
	next = mustJSON(`{"StopSignal":"SIGINT","Entrypoint":["run"],"Cmd":["go"],
		"Labels":{"role":"api","own":"2","org.opencontainers.image.version":"2"},"Env":["LONG=` + strings.Repeat("x", 200) + `b"]}`)
	got = strings.Join(c.changedDefaults(old, next), "; ")
	for _, want := range []string{"StopSignal: SIGTERM → SIGINT", "Healthcheck: ", "label role: web → api", "volume /data ", "LONG: "} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %s", want, got)
		}
	}
	if !strings.Contains(got, "xa → ") || !strings.Contains(got, "xb") {
		t.Errorf("a change late in a long value doesn't show: %s", got)
	}
	for _, not := range []string{"Cmd", "own", "opencontainers"} { // kept, or only describes the image
		if strings.Contains(got, not) {
			t.Errorf("%q in %s", not, got)
		}
	}

	x, y := fromChange(strings.Repeat("😀", 200)+"a", strings.Repeat("😀", 200)+"b", 120)
	if x, y = clip(x, 120), clip(y, 120); !strings.HasSuffix(x, "a") || !strings.HasSuffix(y, "b") || !utf8.ValidString(x+y) {
		t.Errorf("%q %q", x, y)
	}
	if s := clip(strings.Repeat("é", 10), 5); s != "éé…" {
		t.Errorf("clip: %q", s)
	}

	var many, none []string
	for i := range 40 {
		many = append(many, fmt.Sprintf(`"V%d=1"`, i))
		none = append(none, fmt.Sprintf(`"V%d=2"`, i))
	}
	env := func(vs []string) map[string]any { return mustJSON(`{"Env":[` + strings.Join(vs, ",") + `]}`) }
	if n := len(rawContainer{"Config": env(many)}.changedDefaults(env(many), env(none))); n != 40 {
		t.Errorf("%d of 40 changes listed", n)
	}
}

// While an update has the container on trial, nothing else touches it or
// raises the alarm about it.
func TestUpdateIsLeftAlone(t *testing.T) {
	l, e := updateLab(t)
	e.newDies = true
	l.timing.poll = 300 * time.Millisecond
	j, err := l.startUpdate(t.Context(), l.docker[0], "app", digestNew, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range (&server{lab: l}).tools() {
		if x.name == "docker_container_recover" || x.name == "docker_container_action" {
			if _, err := x.run(t.Context(), argReader{"container": "app", "action": "restart"}); !errors.Is(err, errUpdating) {
				t.Errorf("%s during an update: %v", x.name, err)
			}
		}
	}
	if is := l.issues(t.Context()); len(is) != 0 {
		t.Errorf("issues during an update: %+v", is)
	}
	if j, _ = l.jobs.wait(t.Context(), j.ID, 10*time.Second); j.State != jobRolledBack {
		t.Errorf("%+v", j)
	}
}

func TestUpdateRefuses(t *testing.T) {
	l, e := updateLab(t)
	e.digest = "sha256:ccc" // the tag moved after the plan
	if j := runUpdate(t, l); j.State != jobRolledBack || !strings.Contains(j.Summary, "moved") || strings.Contains(strings.Join(e.log, " "), "stop") {
		t.Errorf("%+v %v", j, e.log)
	}
	l, e = updateLab(t)
	e.extra = `,{"Names":["/sidecar"],"HostConfig":{"NetworkMode":"container:oldid0123456789"}}`
	if _, err := l.startUpdate(t.Context(), l.docker[0], "app", digestNew, true); err == nil || !strings.Contains(err.Error(), "sidecar") {
		t.Errorf("a container others share a network with: %v", err)
	}
	l, e = updateLab(t)
	e.byID["oldid0123456789"]["Config"].(map[string]any)["Image"] = "ghcr.io/theshield2594/thicket:latest"
	if _, err := l.startUpdate(t.Context(), l.docker[0], "app", digestNew, true); err == nil {
		t.Error("Thicket must not update itself")
	}
}

func TestParseImage(t *testing.T) {
	for in, want := range map[string]string{
		"nginx": "registry-1.docker.io library/nginx latest", "grafana/grafana:11": "registry-1.docker.io grafana/grafana 11",
		"ghcr.io/a/b:v1": "ghcr.io a/b v1", "reg.lan:5000/x": "reg.lan:5000 x latest",
	} {
		r, err := parseImage(in)
		if got := r.Host + " " + r.Repo + " " + r.Tag; err != nil || got != want {
			t.Errorf("%s: %s %v", in, got, err)
		}
	}
	for _, bad := range []string{"a@sha256:x", "sha256:abc", "", "a:b c"} {
		if _, err := parseImage(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
