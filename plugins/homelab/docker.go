package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// docker talks to one Docker Engine API: a docker-socket-proxy over TCP
// (recommended: it can allow only what the plugin needs) or a socket
// mounted into the container.
type docker struct {
	host   dockerHost
	base   string
	client *http.Client
	apiKey string // set when this host is a Portainer environment
	via    string // "portainer" when reached through Portainer
}

func newDocker(h dockerHost) *docker {
	d := &docker{host: h, base: h.URL, client: httpClient(nil)}
	if path, ok := strings.CutPrefix(h.URL, "unix://"); ok {
		tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dl net.Dialer
			return dl.DialContext(ctx, "unix", path)
		}}
		d.client = &http.Client{Transport: tr, Timeout: 20 * time.Second}
		d.base = "http://docker"
	}
	return d
}

func (d *docker) do(ctx context.Context, method, path string, out any) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, d.base+path, nil)
	if err != nil {
		return nil, err
	}
	if d.apiKey != "" {
		req.Header.Set("X-API-Key", d.apiKey)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("docker host %s: %w", d.host.Name, scrubErr(err))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusForbidden && d.via == "portainer" {
		return nil, fmt.Errorf("portainer refused %s %s on %s (403): the API key's user needs access to this environment (and to operate containers for start/stop/restart)", method, strings.SplitN(path, "?", 2)[0], d.host.Name)
	}
	if resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("docker host %s refused %s %s (403): if it's a docker-socket-proxy, allow it there (CONTAINERS=1, and POST=1 for start/stop/restart)", d.host.Name, method, strings.SplitN(path, "?", 2)[0])
	}
	if resp.StatusCode >= 300 {
		var e struct{ Message string }
		_ = json.Unmarshal(b, &e)
		if e.Message == "" {
			e.Message = resp.Status
		}
		return nil, fmt.Errorf("docker host %s: %s", d.host.Name, e.Message)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			return nil, fmt.Errorf("docker host %s: unexpected answer: %v", d.host.Name, err)
		}
	}
	return b, nil
}

type containerSummary struct {
	Host    string            `json:"host"`
	Name    string            `json:"name"`
	Image   string            `json:"image"`
	State   string            `json:"state"`
	Status  string            `json:"status"`
	Health  string            `json:"health,omitempty"`
	Project string            `json:"compose_project,omitempty"`
	Ignored bool              `json:"ignored,omitempty"`
	labels  map[string]string // not shown
	imageID string
	layout  string // ports, mounts and networks, to notice when they change
}

var healthRE = regexp.MustCompile(`\((healthy|unhealthy|health: starting)\)`)

func (d *docker) containers(ctx context.Context) ([]containerSummary, error) {
	var raw []struct {
		Names   []string
		Image   string
		ImageID string
		State   string
		Status  string
		Labels  map[string]string
		Ports   []struct {
			IP          string
			PrivatePort int
			PublicPort  int
			Type        string
		}
		Mounts []struct {
			Type        string
			Name        string
			Source      string
			Destination string
		}
		NetworkSettings struct{ Networks map[string]any }
	}
	if _, err := d.do(ctx, "GET", "/containers/json?all=true", &raw); err != nil {
		return nil, err
	}
	out := make([]containerSummary, 0, len(raw))
	for _, c := range raw {
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		s := containerSummary{Host: d.host.Name, Name: name, Image: c.Image, State: c.State, Status: c.Status, labels: c.Labels, imageID: c.ImageID,
			Project: c.Labels["com.docker.compose.project"], Ignored: truthy(c.Labels["homelab.ignore"])}
		if m := healthRE.FindStringSubmatch(c.Status); m != nil {
			s.Health = strings.TrimPrefix(m[1], "health: ")
		}
		var parts []string
		for _, p := range c.Ports {
			if p.PublicPort > 0 { // published ones; Docker lists the rest only while it runs
				parts = append(parts, fmt.Sprintf("port %d:%d/%s", p.PublicPort, p.PrivatePort, p.Type))
			}
		}
		for _, m := range c.Mounts {
			from := m.Source
			if m.Type == "volume" {
				from = m.Name
			}
			parts = append(parts, "mount "+from+":"+m.Destination)
		}
		for n := range c.NetworkSettings.Networks {
			parts = append(parts, "network "+n)
		}
		sort.Strings(parts)
		s.layout = strings.Join(slices.Compact(parts), ", ")
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// exitCode reads the code from a status like "Exited (137) 2 hours ago".
var exitRE = regexp.MustCompile(`^Exited \((-?\d+)\)`)

func exitCode(status string) (int, bool) {
	m := exitRE.FindStringSubmatch(status)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

// containerID checks a name or id before it goes into a URL path.
var containerNameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

func checkContainer(name string) (string, error) {
	name = strings.TrimPrefix(strings.TrimSpace(name), "/")
	if !containerNameRE.MatchString(name) {
		return "", errors.New("container must be a container name or id")
	}
	return name, nil
}

// inspect returns what helps diagnose a container, never its
// environment (which often holds passwords).
func (d *docker) inspect(ctx context.Context, name string) (map[string]any, error) {
	var raw struct {
		Name         string
		RestartCount int
		Created      string
		State        struct {
			Status     string
			Running    bool
			Restarting bool
			OOMKilled  bool
			Dead       bool
			ExitCode   int
			Error      string
			StartedAt  string
			FinishedAt string
			Health     *struct {
				Status        string
				FailingStreak int
				Log           []struct {
					End      string
					ExitCode int
					Output   string
				}
			}
		}
		Config struct {
			Image  string
			Labels map[string]string
		}
		HostConfig struct {
			RestartPolicy struct{ Name string }
			Memory        int64
			NanoCpus      int64
		}
		Mounts []struct {
			Type        string
			Source      string
			Destination string
			RW          bool
		}
		NetworkSettings struct {
			Ports    map[string]any
			Networks map[string]any
		}
	}
	if _, err := d.do(ctx, "GET", "/containers/"+url.PathEscape(name)+"/json", &raw); err != nil {
		return nil, err
	}
	out := map[string]any{
		"host":           d.host.Name,
		"name":           strings.TrimPrefix(raw.Name, "/"),
		"image":          raw.Config.Image,
		"created":        raw.Created,
		"restart_policy": raw.HostConfig.RestartPolicy.Name,
		"restart_count":  raw.RestartCount,
		"state": map[string]any{
			"status": raw.State.Status, "running": raw.State.Running, "restarting": raw.State.Restarting,
			"oom_killed": raw.State.OOMKilled, "exit_code": raw.State.ExitCode, "error": raw.State.Error,
			"started_at": raw.State.StartedAt, "finished_at": raw.State.FinishedAt,
		},
		"ports": raw.NetworkSettings.Ports,
	}
	var nets []string
	for n := range raw.NetworkSettings.Networks {
		nets = append(nets, n)
	}
	sort.Strings(nets)
	out["networks"] = nets
	var mounts []string
	for _, m := range raw.Mounts {
		mode := "ro"
		if m.RW {
			mode = "rw"
		}
		mounts = append(mounts, fmt.Sprintf("%s %s -> %s (%s)", m.Type, m.Source, m.Destination, mode))
	}
	out["mounts"] = mounts
	if raw.HostConfig.Memory > 0 {
		out["memory_limit_mb"] = raw.HostConfig.Memory >> 20
	}
	if raw.HostConfig.NanoCpus > 0 {
		out["cpu_limit"] = float64(raw.HostConfig.NanoCpus) / 1e9
	}
	if h := raw.State.Health; h != nil {
		var checks []map[string]any
		for i := max(0, len(h.Log)-3); i < len(h.Log); i++ {
			l := h.Log[i]
			checks = append(checks, map[string]any{"end": l.End, "exit_code": l.ExitCode, "output": clip(l.Output, 600)})
		}
		out["health"] = map[string]any{"status": h.Status, "failing_streak": h.FailingStreak, "last_checks": checks}
	}
	if p := raw.Config.Labels["com.docker.compose.project"]; p != "" {
		out["compose_project"] = p
		out["compose_service"] = raw.Config.Labels["com.docker.compose.service"]
	}
	return out, nil
}

// restartCount is how many times Docker's restart policy restarted the
// container since it was last started by hand.
func (d *docker) restartCount(ctx context.Context, name string) (int, error) {
	var raw struct{ RestartCount int }
	_, err := d.do(ctx, "GET", "/containers/"+url.PathEscape(name)+"/json", &raw)
	return raw.RestartCount, err
}

// logs returns the last lines a container wrote, stdout and stderr
// together.
func (d *docker) logs(ctx context.Context, name string, tail int, since time.Duration) (string, error) {
	q := url.Values{"stdout": {"1"}, "stderr": {"1"}, "timestamps": {"1"}, "tail": {strconv.Itoa(tail)}}
	if since > 0 {
		q.Set("since", strconv.FormatInt(time.Now().Add(-since).Unix(), 10))
	}
	b, err := d.do(ctx, "GET", "/containers/"+url.PathEscape(name)+"/logs?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	return demuxLogs(b), nil
}

// demuxLogs undoes Docker's log framing (an 8-byte header per chunk) for
// containers without a TTY; a TTY container's logs come through as is.
func demuxLogs(b []byte) string {
	if len(b) < 8 || b[0] > 2 || b[1] != 0 || b[2] != 0 || b[3] != 0 {
		return string(b)
	}
	var out strings.Builder
	for len(b) >= 8 {
		n := int(binary.BigEndian.Uint32(b[4:8]))
		b = b[8:]
		if n > len(b) {
			n = len(b)
		}
		out.Write(b[:n])
		b = b[n:]
	}
	return out.String()
}

func (d *docker) action(ctx context.Context, name, action string) error {
	switch action {
	case "start", "stop", "restart":
	default:
		return errors.New("action must be start, stop or restart")
	}
	_, err := d.do(ctx, "POST", "/containers/"+url.PathEscape(name)+"/"+action, nil)
	return err
}

// info is the host's own summary, if the proxy allows it (INFO=1).
func (d *docker) info(ctx context.Context) (map[string]any, error) {
	var raw struct {
		Name              string
		ServerVersion     string
		OperatingSystem   string
		NCPU              int
		MemTotal          int64
		Containers        int
		ContainersRunning int
		Images            int
	}
	if _, err := d.do(ctx, "GET", "/info", &raw); err != nil {
		return nil, err
	}
	return map[string]any{"hostname": raw.Name, "docker_version": raw.ServerVersion, "os": raw.OperatingSystem,
		"cpus": raw.NCPU, "memory_gb": round1(float64(raw.MemTotal) / (1 << 30)), "containers": raw.Containers,
		"running": raw.ContainersRunning, "images": raw.Images}, nil
}

// scrubErr drops the URL from a transport error: it can hold a password
// (https://user:pass@host).
func scrubErr(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func round1(f float64) float64 { return float64(int64(f*10+0.5)) / 10 }
