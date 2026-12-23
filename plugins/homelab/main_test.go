package main

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// --- fake Docker ---

type fakeDocker struct {
	mu      sync.Mutex
	actions []string
}

func (f *fakeDocker) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[
		 {"Names":["/web"],"Image":"nginx","State":"running","Status":"Up 3 hours (healthy)","Labels":{"com.docker.compose.project":"site"}},
		 {"Names":["/db"],"Image":"postgres:16","State":"running","Status":"Up 2 minutes (unhealthy)","Labels":{}},
		 {"Names":["/jellyfin"],"Image":"jellyfin","State":"exited","Status":"Exited (137) 5 minutes ago","Labels":{}},
		 {"Names":["/backup-once"],"Image":"restic","State":"exited","Status":"Exited (0) 1 hour ago","Labels":{}},
		 {"Names":["/flaky"],"Image":"x","State":"restarting","Status":"Restarting (1) 4 seconds ago","Labels":{}},
		 {"Names":["/scratch"],"Image":"x","State":"exited","Status":"Exited (1) 2 days ago","Labels":{"homelab.ignore":"true"}}]`)
	})
	mux.HandleFunc("GET /containers/db/json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"Name":"/db","RestartCount":4,"State":{"Status":"running","Running":true,"ExitCode":0,
		 "Health":{"Status":"unhealthy","FailingStreak":3,"Log":[{"End":"t","ExitCode":1,"Output":"pg_isready: no response"}]}},
		 "Config":{"Image":"postgres:16","Env":["POSTGRES_PASSWORD=hunter2"],"Labels":{}},
		 "HostConfig":{"RestartPolicy":{"Name":"unless-stopped"}},"Mounts":[{"Type":"volume","Source":"pgdata","Destination":"/var/lib/postgresql/data","RW":true}],
		 "NetworkSettings":{"Ports":{},"Networks":{"backend":{}}}}`)
	})
	mux.HandleFunc("GET /containers/{name}/stats", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"memory_stats":{"usage":300,"limit":1000,"stats":{"inactive_file":100}}}`)
	})
	mux.HandleFunc("GET /containers/db/logs", func(w http.ResponseWriter, r *http.Request) {
		// Multiplexed: stdout then stderr.
		for _, c := range []struct {
			stream byte
			text   string
		}{{1, "2026-12-12T10:00:00Z ready\n"}, {2, "2026-12-12T10:01:00Z FATAL: could not open file\n"}} {
			h := make([]byte, 8)
			h[0] = c.stream
			binary.BigEndian.PutUint32(h[4:], uint32(len(c.text)))
			w.Write(h)
			io.WriteString(w, c.text)
		}
	})
	mux.HandleFunc("POST /containers/{name}/{action}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.actions = append(f.actions, r.PathValue("action")+" "+r.PathValue("name"))
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /info", func(w http.ResponseWriter, r *http.Request) { http.Error(w, `{"message":"forbidden"}`, 403) })
	return mux
}

// --- fake Proxmox ---

const pveToken = "root@pam!thicket=0000-1111"

func fakeProxmox(t *testing.T, posts *[]string) http.Handler {
	mux := http.NewServeMux()
	data := func(w http.ResponseWriter, v string) { fmt.Fprintf(w, `{"data":%s}`, v) }
	mux.HandleFunc("/api2/json/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "PVEAPIToken="+pveToken {
			w.WriteHeader(401)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/api2/json")
		switch {
		case r.Method == "POST":
			*posts = append(*posts, path)
			data(w, `"UPID:pve1:x"`)
		case path == "/nodes":
			data(w, `[{"node":"pve1","status":"online","cpu":0.12,"maxcpu":8,"mem":8589934592,"maxmem":34359738368,"uptime":90000},{"node":"pve2","status":"offline"}]`)
		case path == "/cluster/resources" && r.URL.Query().Get("type") == "vm":
			data(w, `[{"id":"qemu/100","vmid":100,"name":"homeassistant","node":"pve1","type":"qemu","status":"running","cpu":0.05,"mem":1,"maxmem":4,"uptime":100},
			 {"id":"qemu/101","vmid":101,"name":"opnsense","node":"pve1","type":"qemu","status":"stopped"},
			 {"id":"lxc/200","vmid":200,"name":"pihole","node":"pve1","type":"lxc","status":"running","disk":97,"maxdisk":100},
			 {"id":"qemu/9000","vmid":9000,"name":"tmpl","node":"pve1","type":"qemu","status":"stopped","template":1}]`)
		case path == "/nodes/pve1/qemu/101/config":
			data(w, `{"onboot":1,"name":"opnsense"}`)
		case path == "/cluster/resources" && r.URL.Query().Get("type") == "storage":
			data(w, `[{"storage":"local-lvm","node":"pve1","status":"available","disk":90,"maxdisk":100,"shared":0},
			 {"storage":"nas","node":"pve1","status":"available","disk":10,"maxdisk":100,"shared":1},
			 {"storage":"nas","node":"pve2","status":"available","disk":10,"maxdisk":100,"shared":1}]`)
		case path == "/cluster/backup", path == "/version":
			data(w, map[bool]string{true: `{"version":"9.0.3"}`, false: `[]`}[path == "/version"])
		case strings.HasSuffix(path, "/config"):
			data(w, `{"cores":2,"description":"root password is hunter2","cipassword":"hunter2"}`)
		case path == "/cluster/tasks":
			now := time.Now().Unix()
			data(w, fmt.Sprintf(`[{"upid":"UPID:pve1:1","node":"pve1","type":"vzdump","id":"100","status":"job errors","starttime":%d,"endtime":%d},
			 {"upid":"UPID:pve1:2","node":"pve1","type":"vzdump","id":"100","status":"OK","starttime":%d,"endtime":%d},
			 {"upid":"UPID:pve1:3","node":"pve1","type":"vzdump","id":"100","status":"job errors","starttime":1,"endtime":2}]`, now-100, now-50, now-100, now-50))
		default:
			t.Errorf("proxmox: unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(404)
		}
	})
	return mux
}

// --- fake TrueNAS (JSON-RPC over a WebSocket) ---

const tnKey = "1-abcdef"

func fakeTrueNAS(t *testing.T, calls ...*[]string) http.Handler {
	var mu sync.Mutex
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/current" || r.Header.Get("Upgrade") != "websocket" {
			w.WriteHeader(404)
			return
		}
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(sum[:]))
		rw.Flush()
		c := &rpc{conn: conn, r: rw.Reader}
		send := func(v any) {
			b, _ := json.Marshal(v)
			// Unmasked, as a server sends; split into two fragments to
			// exercise reassembly.
			half := len(b) / 2
			conn.Write(serverFrame(false, 1, b[:half]))
			conn.Write(serverFrame(true, 0, b[half:]))
		}
		loggedIn := false
		for {
			msg, err := c.readMessage()
			if err != nil {
				return
			}
			var req struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
				Params []any  `json:"params"`
			}
			json.Unmarshal(msg, &req)
			// A notification first, which the client must skip.
			send(map[string]any{"jsonrpc": "2.0", "method": "collection_update", "params": map[string]any{}})
			res := map[string]any{"jsonrpc": "2.0", "id": req.ID}
			switch {
			case req.Method == "auth.login_with_api_key":
				loggedIn = len(req.Params) == 1 && req.Params[0] == tnKey
				res["result"] = loggedIn
			case !loggedIn:
				res["error"] = map[string]any{"code": -32001, "message": "Not authenticated"}
			case req.Method == "pool.query":
				res["result"] = []any{
					map[string]any{"name": "tank", "status": "DEGRADED", "healthy": false, "size": 1000, "allocated": 500, "free": 500,
						"scan": map[string]any{"function": "SCRUB", "state": "FINISHED", "errors": 2, "end_time": map[string]any{"$date": 1765500000000}}},
					map[string]any{"name": "fast", "status": "ONLINE", "healthy": true, "size": 100, "allocated": 20, "free": 80},
				}
			case req.Method == "alert.list":
				res["result"] = []any{
					map[string]any{"uuid": "a1", "level": "CRITICAL", "klass": "SMART", "formatted": "Device /dev/sdb: 8 Currently unreadable sectors", "dismissed": false},
					map[string]any{"uuid": "a2", "level": "INFO", "klass": "Update", "formatted": "An update is available", "dismissed": false},
					map[string]any{"uuid": "a3", "level": "WARNING", "klass": "X", "formatted": "old", "dismissed": true},
				}
			case req.Method == "app.query":
				apps := []any{
					map[string]any{"name": "immich", "state": "CRASHED", "human_version": "1.120.0", "upgrade_available": true},
					map[string]any{"name": "plex", "state": "RUNNING", "human_version": "1.41.0"},
				}
				if len(req.Params) > 0 { // [[["name","=",x]]]
					want := fmt.Sprint(req.Params[0].([]any)[0].([]any)[2])
					var kept []any
					for _, a := range apps {
						if a.(map[string]any)["name"] == want {
							kept = append(kept, a)
						}
					}
					apps = kept
				}
				res["result"] = apps
			case strings.HasPrefix(req.Method, "app."):
				if len(calls) > 0 {
					mu.Lock()
					*calls[0] = append(*calls[0], fmt.Sprint(req.Method, " ", req.Params[0]))
					mu.Unlock()
				}
				res["result"] = 42 // a job id
			case req.Method == "system.info":
				res["result"] = map[string]any{"hostname": "truenas", "version": "TrueNAS-26.04", "uptime_seconds": 3600.0}
			default:
				res["error"] = map[string]any{"code": -32601, "message": "Method not found"}
			}
			send(res)
		}
	})
}

// --- harness ---

type harness struct {
	t       *testing.T
	url     string
	tok     string
	docker  *fakeDocker
	pvePost []string
	tnCalls []string
	ptCalls []string
}

func newHarness(t *testing.T, readOnly bool) *harness {
	h := &harness{t: t, tok: strings.Repeat("k", 40), docker: &fakeDocker{}}
	dsrv := httptest.NewServer(h.docker.handler())
	t.Cleanup(dsrv.Close)
	psrv := httptest.NewTLSServer(fakeProxmox(t, &h.pvePost))
	t.Cleanup(psrv.Close)
	tsrv := httptest.NewServer(fakeTrueNAS(t, &h.tnCalls))
	t.Cleanup(tsrv.Close)
	ptsrv := httptest.NewServer(fakePortainer(t, &h.ptCalls))
	t.Cleanup(ptsrv.Close)
	fp := sha256.Sum256(psrv.Certificate().Raw)
	envs := map[string]string{
		"HOMELAB_DOCKER_HOSTS":        "nas=" + strings.Replace(dsrv.URL, "http://", "tcp://", 1),
		"HOMELAB_PROXMOX_URL":         psrv.URL,
		"HOMELAB_PROXMOX_TOKEN":       pveToken,
		"HOMELAB_PROXMOX_FINGERPRINT": hex.EncodeToString(fp[:]),
		"HOMELAB_TRUENAS_URL":         tsrv.URL,
		"HOMELAB_TRUENAS_API_KEY":     tnKey,
		"HOMELAB_PORTAINER_URL":       ptsrv.URL,
		"HOMELAB_PORTAINER_API_KEY":   ptKey,
	}
	if readOnly {
		envs["HOMELAB_READ_ONLY"] = "true"
	}
	cfg, err := loadConfig(func(k string) string { return envs[k] })
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "token")
	os.WriteFile(file, []byte(h.tok), 0o600)
	srv := httptest.NewServer((&server{tokenFile: file, lab: newLab(cfg, nil)}).handler())
	t.Cleanup(srv.Close)
	h.url = srv.URL
	return h
}

func (h *harness) rpc(method string, params any) map[string]any {
	h.t.Helper()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, _ := http.NewRequest("POST", h.url+"/mcp", strings.NewReader(string(b)))
	req.Header.Set("Authorization", "Bearer "+h.tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Result map[string]any `json:"result"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	return out.Result
}

// call runs a tool and returns its text and whether it was an error.
func (h *harness) call(name string, args map[string]any) (string, bool) {
	h.t.Helper()
	res := h.rpc("tools/call", map[string]any{"name": name, "arguments": args})
	content, _ := res["content"].([]any)
	if len(content) == 0 {
		h.t.Fatalf("%s: no content: %v", name, res)
	}
	isErr, _ := res["isError"].(bool)
	return content[0].(map[string]any)["text"].(string), isErr
}

func (h *harness) toolNames() map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, t := range h.rpc("tools/list", nil)["tools"].([]any) {
		m := t.(map[string]any)
		out[m["name"].(string)] = m
	}
	return out
}

func TestAuth(t *testing.T) {
	h := newHarness(t, false)
	req, _ := http.NewRequest("POST", h.url+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Authorization", "Bearer wrong")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 401 {
		t.Fatalf("wrong token: %v %v", resp.StatusCode, err)
	}
	if resp, err := http.Get(h.url + "/health"); err != nil || resp.StatusCode != 200 {
		t.Fatalf("health: %v", err)
	}
}

func TestToolsListAndReadOnly(t *testing.T) {
	ts := newHarness(t, false).toolNames()
	for _, n := range []string{"homelab_overview", "homelab_issues", "docker_containers", "docker_inspect", "docker_logs", "docker_container_action",
		"proxmox_nodes", "proxmox_guests", "proxmox_storage", "proxmox_failed_tasks", "proxmox_guest_action", "truenas_pools", "truenas_alerts",
		"truenas_apps", "truenas_app_action", "portainer_environments", "portainer_stacks", "portainer_stack_file", "portainer_stack_action",
		"docker_container_recover", "proxmox_guest_recover", "truenas_app_recover"} {
		if ts[n] == nil {
			t.Errorf("missing tool %s", n)
		}
	}
	for n, d := range ts {
		ro := d["annotations"].(map[string]any)["readOnlyHint"].(bool)
		if want := !strings.HasSuffix(n, "_action") && !strings.HasSuffix(n, "_recover") && n != "docker_container_update"; ro != want {
			t.Errorf("%s: readOnlyHint %v, want %v", n, ro, want)
		}
	}
	for n, d := range ts {
		meta, _ := d["_meta"].(map[string]any)
		_, hinted := meta[autofixHint]
		if want := strings.HasSuffix(n, "_recover"); hinted != want {
			t.Errorf("%s: autofix hint %v, want %v", n, hinted, want)
		}
	}
	ro := newHarness(t, true).toolNames()
	for n, d := range ro {
		if !d["annotations"].(map[string]any)["readOnlyHint"].(bool) {
			t.Errorf("read-only mode still offers %s", n)
		}
	}
}

func TestNothingConfigured(t *testing.T) {
	cfg, err := loadConfig(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	s := &server{lab: newLab(cfg, nil)}
	if n := len(s.tools()); n != 3 {
		t.Fatalf("with nothing set up, want only the three homelab tools, got %d", n)
	}
	out, _ := s.tools()[0].run(t.Context(), nil)
	if !strings.Contains(out, "HOMELAB_DOCKER_HOSTS") {
		t.Fatalf("overview should say how to set up: %s", out)
	}
}

func TestIssues(t *testing.T) {
	h := newHarness(t, false)
	out, isErr := h.call("homelab_issues", nil)
	if isErr {
		t.Fatal(out)
	}
	var is []issue
	if err := json.Unmarshal([]byte(out), &is); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	got := map[string]issue{}
	for _, i := range is {
		got[i.ID] = i
	}
	want := []string{
		"docker:nas:db:unhealthy", "docker:nas:jellyfin:exited:137", "docker:nas:flaky:restarting",
		"proxmox:node:pve2:offline", "proxmox:storage:pve1:local-lvm:warning", "proxmox:guest:101:stopped",
		"proxmox:guest:200:disk:critical", "proxmox:task:UPID:pve1:1",
		"truenas:pool:tank:DEGRADED", "truenas:pool:tank:scan-errors:2", "truenas:alert:a1", "truenas:app:immich:crashed",
		"docker:edge-box:grafana:unhealthy",
	}
	for _, id := range want {
		if _, ok := got[id]; !ok {
			t.Errorf("missing issue %s", id)
		}
	}
	for _, id := range []string{"docker:nas:backup-once:exited:0", "docker:nas:scratch:exited:1", "truenas:alert:a2", "truenas:alert:a3", "proxmox:task:UPID:pve1:3"} {
		if _, ok := got[id]; ok {
			t.Errorf("unexpected issue %s", id)
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %d issues, want %d: %s", len(got), len(want), out)
	}
	if !strings.Contains(got["docker:nas:jellyfin:exited:137"].Summary, "out of memory") {
		t.Errorf("exit 137 should mention memory: %+v", got["docker:nas:jellyfin:exited:137"])
	}
	if is[0].Severity != "critical" {
		t.Errorf("critical issues come first: %+v", is[0])
	}
	// The same state gives the same list: triggers fire only on change.
	again, _ := h.call("homelab_issues", nil)
	if again != out {
		t.Errorf("issues aren't stable between checks:\n%s\n---\n%s", out, again)
	}
}

func TestDockerTools(t *testing.T) {
	h := newHarness(t, false)
	out, _ := h.call("docker_inspect", map[string]any{"container": "db"})
	if !strings.Contains(out, "pg_isready: no response") || !strings.Contains(out, "unless-stopped") {
		t.Errorf("inspect: %s", out)
	}
	if strings.Contains(out, "hunter2") {
		t.Fatal("inspect leaked the container's environment")
	}
	out, _ = h.call("docker_logs", map[string]any{"container": "db", "lines": 50})
	if !strings.Contains(out, "ready\n") || !strings.Contains(out, "FATAL") || strings.Contains(out, "\x01") {
		t.Errorf("logs not demultiplexed: %q", out)
	}
	out, _ = h.call("docker_logs", map[string]any{"container": "db", "contains": "fatal"})
	if strings.Contains(out, "ready") || !strings.Contains(out, "FATAL") {
		t.Errorf("contains filter: %q", out)
	}
	if out, isErr := h.call("docker_logs", map[string]any{"container": "../../etc"}); !isErr {
		t.Errorf("bad container name accepted: %s", out)
	}
	if out, isErr := h.call("docker_container_action", map[string]any{"container": "jellyfin", "action": "restart"}); isErr || !strings.Contains(out, "restarted jellyfin on nas") {
		t.Errorf("restart: %s", out)
	}
	if out, isErr := h.call("docker_container_action", map[string]any{"container": "jellyfin", "action": "rm"}); !isErr {
		t.Errorf("unknown action accepted: %s", out)
	}
	if len(h.docker.actions) != 1 || h.docker.actions[0] != "restart jellyfin" {
		t.Errorf("actions: %v", h.docker.actions)
	}
	out, _ = h.call("docker_containers", nil)
	if !strings.Contains(out, `"compose_project": "site"`) || !strings.Contains(out, `"health": "unhealthy"`) {
		t.Errorf("containers: %s", out)
	}
}

func TestProxmoxTools(t *testing.T) {
	h := newHarness(t, false)
	out, _ := h.call("proxmox_storage", nil)
	if strings.Count(out, `"storage": "nas"`) != 1 {
		t.Errorf("shared storage should be listed once: %s", out)
	}
	out, _ = h.call("proxmox_guests", nil)
	if strings.Contains(out, "tmpl") {
		t.Errorf("templates shouldn't be listed: %s", out)
	}
	if out, isErr := h.call("proxmox_guest_action", map[string]any{"guest": "opnsense", "action": "start"}); isErr {
		t.Fatal(out)
	}
	if len(h.pvePost) != 1 || h.pvePost[0] != "/nodes/pve1/qemu/101/status/start" {
		t.Errorf("posts: %v", h.pvePost)
	}
	if out, isErr := h.call("proxmox_guest_action", map[string]any{"guest": "101", "action": "destroy"}); !isErr {
		t.Errorf("unknown action accepted: %s", out)
	}
}

func TestProxmoxPinMismatch(t *testing.T) {
	var posts []string
	srv := httptest.NewTLSServer(fakeProxmox(t, &posts))
	defer srv.Close()
	tc, err := tlsFor(strings.Repeat("ab", 32), "")
	if err != nil {
		t.Fatal(err)
	}
	p := newProxmox(&apiTarget{URL: srv.URL, Secret: pveToken, TLS: tc})
	if _, _, err := p.nodes(t.Context()); err == nil || !strings.Contains(err.Error(), "fingerprint") {
		t.Fatalf("a wrong pin must be refused: %v", err)
	}
	if strings.Contains(fmt.Sprint(err), pveToken) {
		t.Fatal("error shows the token")
	}
}

func TestTrueNASTools(t *testing.T) {
	h := newHarness(t, false)
	out, isErr := h.call("truenas_pools", nil)
	if isErr || !strings.Contains(out, `"pool": "tank"`) || !strings.Contains(out, `"type": "scrub"`) {
		t.Errorf("pools: %s", out)
	}
	out, _ = h.call("truenas_alerts", nil)
	if strings.Contains(out, "old") || !strings.Contains(out, "unreadable sectors") {
		t.Errorf("alerts: %s", out)
	}
	srv := httptest.NewServer(fakeTrueNAS(t))
	defer srv.Close()
	n := newTrueNAS(&apiTarget{URL: srv.URL, Secret: "wrong"})
	if _, err := n.pools(t.Context()); err == nil || !strings.Contains(err.Error(), "refused the API key") {
		t.Fatalf("wrong key: %v", err)
	}
}

func TestOverview(t *testing.T) {
	h := newHarness(t, false)
	out, isErr := h.call("homelab_overview", nil)
	if isErr {
		t.Fatal(out)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"docker", "proxmox", "truenas", "issues"} {
		if v[k] == nil {
			t.Errorf("overview lacks %s: %s", k, out)
		}
	}
	for _, secret := range []string{pveToken, tnKey} {
		if strings.Contains(out, secret) {
			t.Fatal("overview shows a secret")
		}
	}
}

func TestUnreachableIsAnIssue(t *testing.T) {
	cfg, _ := loadConfig(func(k string) string {
		return map[string]string{"HOMELAB_DOCKER_HOSTS": "gone=tcp://127.0.0.1:1"}[k]
	})
	is := newLab(cfg, nil).issues(t.Context())
	if len(is) != 1 || is[0].ID != "unreachable:docker:gone" || is[0].Severity != "critical" {
		t.Fatalf("%+v", is)
	}
}

func TestConfig(t *testing.T) {
	hosts, err := parseDockerHosts("nas=tcp://10.0.0.2:2375, unix:///var/run/docker.sock,https://pi.lan:2376")
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 3 || hosts[0].URL != "http://10.0.0.2:2375" || hosts[1].Name != "local" || hosts[2].Name != "pi.lan" {
		t.Fatalf("%+v", hosts)
	}
	if _, err := parseDockerHosts("a=tcp://x, a=tcp://y"); err == nil {
		t.Error("duplicate names accepted")
	}
	if _, err := parseDockerHosts("ftp://x"); err == nil {
		t.Error("bad scheme accepted")
	}
	_, err = loadConfig(func(k string) string {
		return map[string]string{"HOMELAB_PROXMOX_URL": "https://pve:8006", "HOMELAB_STORAGE_WARN_PERCENT": "200"}[k]
	})
	if err == nil || !strings.Contains(err.Error(), "HOMELAB_PROXMOX_TOKEN") || !strings.Contains(err.Error(), "WARN_PERCENT") {
		t.Fatalf("config problems: %v", err)
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "key"), []byte("filekey\n"), 0o600)
	cfg, err := loadConfig(func(k string) string {
		return map[string]string{"HOMELAB_TRUENAS_URL": "https://nas", "HOMELAB_TRUENAS_API_KEY_FILE": filepath.Join(dir, "key"), "HOMELAB_TRUENAS_INSECURE": "true"}[k]
	})
	if err != nil || cfg.TrueNAS.Secret != "filekey" || !cfg.TrueNAS.TLS.InsecureSkipVerify {
		t.Fatalf("%v %+v", err, cfg.TrueNAS)
	}
}

func TestDemuxTTY(t *testing.T) {
	if got := demuxLogs([]byte("plain tty output\n")); got != "plain tty output\n" {
		t.Fatal(got)
	}
}

func serverFrame(fin bool, op byte, p []byte) []byte {
	h := []byte{op}
	if fin {
		h[0] |= 0x80
	}
	switch n := len(p); {
	case n < 126:
		h = append(h, byte(n))
	case n < 1<<16:
		h = append(h, 126, byte(n>>8), byte(n))
	default:
		h = append(h, 127)
		h = binary.BigEndian.AppendUint64(h, uint64(n))
	}
	return append(h, p...)
}

// --- fake Portainer ---

const ptKey = "ptr_secretkey"

func fakePortainer(t *testing.T, calls *[]string) http.Handler {
	var mu sync.Mutex
	rec := func(s string) { mu.Lock(); *calls = append(*calls, s); mu.Unlock() }
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/endpoints", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"Id":2,"Name":"Edge Box","Type":2,"Status":1},{"Id":3,"Name":"k8s","Type":5,"Status":1}]`)
	})
	mux.HandleFunc("GET /api/endpoints/2/docker/containers/json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"Names":["/grafana"],"Image":"grafana/grafana","State":"running","Status":"Up 1 hour (unhealthy)","Labels":{"com.docker.compose.project":"monitoring"}}]`)
	})
	mux.HandleFunc("POST /api/endpoints/2/docker/containers/{name}/{action}", func(w http.ResponseWriter, r *http.Request) {
		rec(r.PathValue("action") + " " + r.PathValue("name"))
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/stacks", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"Id":7,"Name":"monitoring","Type":2,"Status":1,"EndpointId":2,"Env":[{"name":"GF_ADMIN_PASSWORD","value":"s3cret"}]}]`)
	})
	mux.HandleFunc("GET /api/stacks/7/file", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"StackFileContent":"services:\n  grafana:\n    image: grafana/grafana\n    environment:\n      GF_SECURITY_ADMIN_PASSWORD: hunter2\n      GF_DB: ${DB}\n"}`)
	})
	mux.HandleFunc("PUT /api/stacks/7", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		rec(fmt.Sprintf("redeploy 7 endpoint=%s pull=%v env=%v", r.URL.Query().Get("endpointId"), body["pullImage"], body["env"]))
		fmt.Fprint(w, `{}`)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != ptKey {
			w.WriteHeader(401)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func TestPortainer(t *testing.T) {
	h := newHarness(t, false)
	out, _ := h.call("docker_containers", map[string]any{"host": "edge-box"})
	if !strings.Contains(out, `"name": "grafana"`) {
		t.Fatalf("portainer environment as a docker host: %s", out)
	}
	if out, isErr := h.call("docker_container_action", map[string]any{"container": "grafana", "action": "restart"}); isErr {
		t.Fatal(out)
	}
	out, _ = h.call("portainer_stacks", nil)
	if !strings.Contains(out, `"environment": "Edge Box"`) || !strings.Contains(out, "GF_ADMIN_PASSWORD") || strings.Contains(out, "s3cret") {
		t.Errorf("stacks (names, never values): %s", out)
	}
	out, _ = h.call("portainer_stack_file", map[string]any{"stack": "monitoring"})
	if strings.Contains(out, "hunter2") || !strings.Contains(out, "${DB}") || !strings.Contains(out, "[hidden]") {
		t.Errorf("stack file should hide secrets: %s", out)
	}
	if out, isErr := h.call("portainer_stack_action", map[string]any{"stack": "7", "action": "redeploy"}); isErr {
		t.Fatal(out)
	}
	want := []string{"restart grafana", "redeploy 7 endpoint=2 pull=true env=[map[name:GF_ADMIN_PASSWORD value:s3cret]]"}
	if fmt.Sprint(h.ptCalls) != fmt.Sprint(want) {
		t.Errorf("portainer calls: %v", h.ptCalls)
	}
	out, _ = h.call("portainer_environments", nil)
	if !strings.Contains(out, `"docker_host": "edge-box"`) || !strings.Contains(out, `"type": "kubernetes"`) {
		t.Errorf("environments: %s", out)
	}
}

func TestRecover(t *testing.T) {
	h := newHarness(t, false)
	for i := range 3 {
		if out, isErr := h.call("docker_container_recover", map[string]any{"container": "jellyfin", "action": "start"}); isErr {
			t.Fatalf("recovery %d: %s", i, out)
		}
	}
	out, isErr := h.call("docker_container_recover", map[string]any{"container": "jellyfin", "action": "start"})
	if !isErr || !strings.Contains(out, "real fix") {
		t.Fatalf("a 4th recovery in an hour must be refused: %s", out)
	}
	if out, isErr := h.call("docker_container_recover", map[string]any{"container": "jellyfin", "action": "stop"}); !isErr {
		t.Errorf("recover must not stop: %s", out)
	}
	if len(h.docker.actions) != 3 {
		t.Errorf("actions: %v", h.docker.actions)
	}
	if out, isErr := h.call("proxmox_guest_recover", map[string]any{"guest": "opnsense"}); isErr {
		t.Fatal(out)
	}
	if len(h.pvePost) != 1 || h.pvePost[0] != "/nodes/pve1/qemu/101/status/start" {
		t.Errorf("posts: %v", h.pvePost)
	}
	if out, isErr := h.call("truenas_app_recover", map[string]any{"app": "immich", "action": "redeploy"}); isErr {
		t.Fatal(out)
	}
	if out, isErr := h.call("truenas_app_recover", map[string]any{"app": "nope", "action": "start"}); !isErr {
		t.Errorf("unknown app accepted: %s", out)
	}
	if out, isErr := h.call("truenas_app_recover", map[string]any{"app": "immich", "action": "stop"}); !isErr {
		t.Errorf("recover must not stop: %s", out)
	}
	if fmt.Sprint(h.tnCalls) != "[app.redeploy immich]" {
		t.Errorf("truenas calls: %v", h.tnCalls)
	}
	out, _ = h.call("truenas_apps", nil)
	if !strings.Contains(out, `"state": "crashed"`) || !strings.Contains(out, `"upgrade_available": true`) {
		t.Errorf("apps: %s", out)
	}
}

func TestRedactAddresses(t *testing.T) {
	for in, want := range map[string]string{
		"DATABASE_URL: postgres://app:pa$$word@db/app":    "DATABASE_URL: postgres://app:[hidden]@db/app",
		"U: postgres://app:p@ss/w$ord@db:5432/app":        "U: postgres://app:[hidden]@db:5432/app",
		"U: postgres://app:${DB_PW}@db/app":               "U: postgres://app:${DB_PW}@db/app",
		"U: postgres://app:${DB_PW:-letmein}@db/app":      "U: postgres://app:[hidden]@db/app",
		"U: https://ghp_0123456789abcdef@github.com/a/b":  "U: https://[hidden]@github.com/a/b",
		"U: ssh://git@github.com/a/b":                     "U: ssh://git@github.com/a/b",
		"U: http://web:8080/x":                            "U: http://web:8080/x",
		"U: redis://:hunter2@r,redis://:hunter3@s":        "U: redis://:[hidden]@r,redis://:[hidden]@s",
		"U: postgres://app:one,two@db/app":                "U: postgres://app:[hidden]@db/app",
		"U: mongodb://app:one,two@a:1,b:2/app":            "U: mongodb://app:[hidden]@a:1,b:2/app",
		"U: redis://r:6379,redis://:a,b@s":                "U: redis://r:6379,redis://:[hidden]@s",
		"U: postgres://app:it's@db/app":                   "U: postgres://app:[hidden]@db/app",
		`U: postgres://app:one',two@db/app`:               `U: postgres://app:[hidden]@db/app`,
		`U: postgres://app:one",'two@db/app`:              `U: postgres://app:[hidden]@db/app`,
		`U: ["http://web:80","redis://:a@s"]`:             `U: ["http://web:80","redis://:[hidden]@s"]`,
		"DSN: app:pw@tcp(db:3306)/x":                      "DSN: app:[hidden]@tcp(db:3306)/x",
		"DSN: app:p@s/s:w@tcp(db:3306)/x":                 "DSN: app:[hidden]@tcp(db:3306)/x",
		"DSN: app:${PW}@tcp(db:3306)/x":                   "DSN: app:${PW}@tcp(db:3306)/x",
		"image: reg:5000/app:1@sha256:abc":                "image: reg:5000/app:1@sha256:abc",
		"image: postgres:16@sha256:abc":                   "image: postgres:16@sha256:abc",
		"U: jdbc:x://db/a?user=app&password=pw&ssl=1":     "U: jdbc:x://db/a?user=app&password=[hidden]&ssl=1",
		"U: postgres://db/a?password=p@q":                 "U: postgres://db/a?password=[hidden]",
		"U: postgres://db/a?password=${PW}":               "U: postgres://db/a?password=${PW}",
		"U: \"http://x/?api_key=k\"":                      "U: \"http://x/?api_key=[hidden]\"",
		"C: Server=db;Password=a;b":                       "C: Server=db;Password=[hidden]",
		"command: run --db-password=pw --port=80":         "command: run --db-password=[hidden] --port=80",
		"- DB_PASSWORD=${PW:?set it}":                     "- DB_PASSWORD=${PW:?set it}",
		"U: postgres://app:onetoken=two@db/app":           "U: postgres://app:[hidden]@",
		"U: postgres://app:token=@&one@db/a?password=x@y": "U: postgres://app:[hidden]@",
		"DSN: app:onetoken=two@tcp(db)/x":                 "DSN: app:[hidden]@",
		"U: postgres://app:one@db/a?password=p@q":         "U: postgres://app:[hidden]@",
		`U: ["https://db/a?password=pw","https://db/b"]`:  `U: ["https://db/a?password=[hidden]","https://db/b"]`,
		`command: run --token="${PW}" x`:                  `command: run --token="${PW}" x`,
		`command: run --token="${PW:-pw}" x`:              `command: run --token=[hidden] x`,
		`command: run --token="a b" x`:                    `command: run --token=[hidden] x`,
		"- 8080:80":                                       "- 8080:80",
		`U: "http://web:80"`:                              `U: "http://web:80"`,
		"U: smtp://me@home.org:pw@mail:25":                "U: smtp://me@home.org:[hidden]@mail:25",
		"U: smtp://o'brien:pw@mail:25":                    "U: smtp://o'brien:[hidden]@mail:25",
		"U: https://ghp_0123456789abcdef:x@github.com/a":  "U: https://[hidden]:[hidden]@github.com/a",
		"DB_PASSWORD: ${DB_PW:-letmein}":                  "DB_PASSWORD: [hidden]",
		"DB_PASSWORD: ${DB_PW:?set it}":                   "DB_PASSWORD: ${DB_PW:?set it}",
	} {
		if got := redactCompose(in); got != want {
			t.Errorf("%s\n got %s\nwant %s", in, got, want)
		}
	}
}

func TestRedactCompose(t *testing.T) {
	in := "x:\n  DB_PASSWORD: abc\n  - API_KEY=xyz\n  PASS: ${FROM_ENV}\n  image: foo\n"
	out := redactCompose(in)
	if strings.Contains(out, "abc") || strings.Contains(out, "xyz") || !strings.Contains(out, "${FROM_ENV}") || !strings.Contains(out, "image: foo") {
		t.Fatal(out)
	}
}
