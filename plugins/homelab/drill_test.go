package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// drillPVE is a Proxmox with guest 100, a backup of it, and id 900 free.
type drillPVE struct {
	mu       sync.Mutex
	log      []string
	config   map[string]any // the copy's
	running  bool
	keepNet  bool // the network card can't be removed
	restore  string
	diesSoon bool
	conf     string // the backup's settings
	taken    string // someone else has the id by the time the drill ends
}

func (f *drillPVE) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r.ParseForm()
	data := func(v any) { json.NewEncoder(w).Encode(map[string]any{"data": v}) }
	raw := func(s string) { fmt.Fprintf(w, `{"data":%s}`, s) }
	p := strings.TrimPrefix(r.URL.Path, "/api2/json")
	if r.Method != "GET" {
		f.log = append(f.log, r.Method+" "+p)
	}
	switch {
	case p == "/cluster/resources" && r.URL.Query().Get("type") == "vm":
		raw(`[{"vmid":100,"name":"web","node":"n1","type":"qemu","status":"running","maxmem":1073741824,"maxdisk":10737418240}]`)
	case p == "/cluster/resources":
		raw(`[{"storage":"fast","node":"n1","status":"available","disk":0,"maxdisk":107374182400}]`)
	case p == "/nodes":
		raw(`[{"node":"n1","status":"online","mem":0,"maxmem":34359738368}]`)
	case p == "/nodes/n1/storage":
		raw(`[{"storage":"pbs","content":"backup"}]`)
	case p == "/nodes/n1/storage/pbs/content":
		raw(`[{"volid":"pbs:old","vmid":100,"ctime":10},{"volid":"pbs:new","vmid":100,"ctime":1700000000}]`)
	case p == "/nodes/n1/vzdump/extractconfig":
		if f.conf == "" {
			f.conf = "name: web\nmemory: 1024\nscsi0: pbs:x,size=10G\n"
		}
		data(f.conf)
	case p == "/cluster/nextid":
		raw(`"900"`)
	case p == "/nodes/n1/qemu" && r.Method == "POST":
		if r.Form.Get("archive") != "pbs:new" || r.Form.Get("vmid") != "900" || r.Form.Get("unique") != "1" || r.Form.Get("force") != "" {
			http.Error(w, "bad restore", 400)
			return
		}
		f.config = map[string]any{"name": "web", "onboot": 1, "scsi0": "fast:vm-900-disk-0,size=10G", "ide2": "local:iso/x.iso,media=cdrom",
			"net0": "virtio=AA,bridge=vmbr0", "hostpci0": "01:00", "hookscript": "local:snippets/x", "serial0": "socket"}
		data("UPID:restore")
	case strings.HasPrefix(p, "/nodes/n1/tasks/"):
		exit := "OK"
		if strings.Contains(p, "restore") && f.restore != "" {
			exit = f.restore
		}
		data(map[string]any{"status": "stopped", "exitstatus": exit})
	case p == "/nodes/n1/qemu/900/config" && r.Method == "GET":
		data(f.config)
	case p == "/nodes/n1/qemu/900/config":
		f.config["name"], f.config["onboot"] = r.Form.Get("name"), r.Form.Get("onboot")
		for _, k := range strings.Split(r.Form.Get("delete"), ",") {
			if k != "net0" || !f.keepNet {
				delete(f.config, k)
			}
		}
		data(nil)
	case p == "/nodes/n1/qemu/900/status/start":
		f.running = true
		if f.taken != "" {
			f.config = map[string]any{"name": f.taken}
		}
		data("UPID:start")
	case p == "/nodes/n1/qemu/900/status/current":
		data(map[string]any{"status": map[bool]string{true: "running", false: "stopped"}[f.running && !f.diesSoon]})
	case p == "/nodes/n1/qemu/900/status/stop", p == "/nodes/n1/qemu/900":
		data("UPID:x")
	default:
		http.Error(w, "unexpected "+r.Method+" "+p, 500)
	}
}

func runDrill(t *testing.T, f *drillPVE) job {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	l := newLab(&config{Proxmox: &apiTarget{URL: srv.URL, Secret: "x"}, Drills: true, DrillStorage: "fast"}, nil)
	l.drillTiming = drillTiming{poll: time.Millisecond, steady: 5 * time.Millisecond, boot: time.Second, restore: time.Second}
	j, err := l.startDrill(t.Context(), "web")
	if err != nil {
		t.Fatal(err)
	}
	if j, err = l.jobs.wait(t.Context(), j.ID, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	return j
}

func TestDrill(t *testing.T) {
	f := &drillPVE{}
	j := runDrill(t, f)
	if j.State != jobOK || !strings.Contains(j.Summary, "isn't proven") {
		t.Fatalf("without a guest agent it must not claim more than it saw: %+v", j)
	}
	want := "POST /nodes/n1/qemu, PUT /nodes/n1/qemu/900/config, POST /nodes/n1/qemu/900/status/start, POST /nodes/n1/qemu/900/status/stop, DELETE /nodes/n1/qemu/900"
	if got := strings.Join(f.log, ", "); got != want {
		t.Errorf("calls:\n%s\nwant\n%s", got, want)
	}
}

func TestDrillNeverStartsAnUnsafeCopy(t *testing.T) {
	f := &drillPVE{keepNet: true}
	j := runDrill(t, f)
	got := strings.Join(f.log, ", ")
	if j.State != jobFailed || strings.Contains(got, "status/start") || !strings.HasSuffix(got, "DELETE /nodes/n1/qemu/900") {
		t.Errorf("%+v\n%s", j, got)
	}
}

func TestDrillFailures(t *testing.T) {
	f := &drillPVE{restore: "unable to restore: corrupt"}
	if j := runDrill(t, f); j.State != jobFailed || !strings.Contains(j.Summary, "corrupt") || strings.Contains(strings.Join(f.log, " "), "DELETE") {
		t.Errorf("a failed restore deletes nothing: %+v %v", j, f.log)
	}
	f = &drillPVE{diesSoon: true}
	if j := runDrill(t, f); j.State != jobFailed || !strings.Contains(j.Summary, "stay up") || !strings.Contains(strings.Join(f.log, " "), "DELETE") {
		t.Errorf("%+v %v", j, f.log)
	}
}

// The id can pass to another guest while the drill runs: that one is not
// the drill's to delete.
func TestDrillDeletesOnlyItsCopy(t *testing.T) {
	for _, name := range []string{"somebody-elses", "web"} { // web: restored from the same backup
		f := &drillPVE{taken: name}
		j := runDrill(t, f)
		got := strings.Join(f.log, " ")
		if j.State != jobFailed || strings.Contains(got, "DELETE") || strings.Contains(got, "status/stop") || !strings.Contains(j.Summary, name) {
			t.Errorf("%s: %+v\n%s", name, j, got)
		}
	}
}

func TestDrillNeedsWhatTheBackupNeeds(t *testing.T) {
	n := parseNeeds("name: web\nmemory: current=4096\nscsi0: a:1,size=32G\nscsi1: a:2,size=512M,backup=0\nide2: local:iso/x.iso,media=cdrom,size=4G\nmp0: a:3,mp=/x,size=1T\n[old]\nmemory: 1\n")
	if n.memory != 4<<30 || n.disk != 32<<30+1<<40 {
		t.Errorf("%+v", n)
	}
	// The guest has 1 GB today, and had 64 GB when it was backed up.
	srv := httptest.NewServer(&drillPVE{conf: "memory: 65536\nscsi0: a:1,size=10G\n"})
	defer srv.Close()
	l := newLab(&config{Proxmox: &apiTarget{URL: srv.URL, Secret: "x"}, Drills: true, DrillStorage: "fast"}, nil)
	if _, err := l.startDrill(t.Context(), "web"); err == nil || !strings.Contains(err.Error(), "memory") {
		t.Errorf("%v", err)
	}
}

func TestSafeCopy(t *testing.T) {
	ok := map[string]any{"name": "thicket-drill-900", "scsi0": "fast:vm-900-disk-0", "sata0": "dir:900/vm-900-disk-1.qcow2", "ide2": "none,media=cdrom", "ide0": "local:iso/x.iso,media=cdrom", "ide1": "fast:vm-900-cloudinit,media=cdrom"}
	if err := safeCopy(ok, 900); err != nil {
		t.Error(err)
	}
	for k, v := range map[string]string{"scsi1": "fast:vm-100-disk-0", "scsi2": "/dev/sdb", "net0": "x", "mp0": "/tank/data,mp=/data", "args": "-x", "name": "web", "serial1": "/dev/ttyS0", "scsi3": "fast:vm-1900-disk-0", "scsi4": "fast:vm-100-disk-0,media=cdrom"} {
		c := map[string]any{}
		for a, b := range ok {
			c[a] = b
		}
		c[k] = v
		if safeCopy(c, 900) == nil {
			t.Errorf("%s=%s was allowed", k, v)
		}
	}
}

func TestDrillIsOptIn(t *testing.T) {
	if newHarness(t, false).toolNames()["proxmox_restore_drill"] != nil {
		t.Error("restore drills must be switched on first")
	}
}
