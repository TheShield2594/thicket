package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// truenas talks to TrueNAS's JSON-RPC 2.0 API over a WebSocket
// (/api/current, 25.04 and later; the old REST API is gone in 26). Each
// use opens a connection, logs in with the API key, makes its calls and
// closes.
type truenas struct {
	t    *apiTarget
	path string // tests point this elsewhere
}

func newTrueNAS(t *apiTarget) *truenas { return &truenas{t: t, path: "/api/current"} }

type rpc struct {
	conn net.Conn
	r    *bufio.Reader
	id   int
}

func (n *truenas) session(ctx context.Context, f func(call func(method string, params []any, out any) error) error) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, err := n.dial(ctx)
	if err != nil {
		return fmt.Errorf("truenas: %w", err)
	}
	defer c.conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.conn.SetDeadline(dl)
	}
	var ok bool
	if err := c.call("auth.login_with_api_key", []any{n.t.Secret}, &ok); err != nil {
		return fmt.Errorf("truenas: logging in: %w", err)
	}
	if !ok {
		return errors.New("truenas refused the API key: check HOMELAB_TRUENAS_API_KEY")
	}
	return f(func(method string, params []any, out any) error {
		if err := c.call(method, params, out); err != nil {
			return fmt.Errorf("truenas %s: %w", method, err)
		}
		return nil
	})
}

func (n *truenas) dial(ctx context.Context) (*rpc, error) {
	u, err := url.Parse(n.t.URL)
	if err != nil {
		return nil, err
	}
	host := u.Host
	if u.Port() == "" {
		if u.Scheme == "https" {
			host += ":443"
		} else {
			host += ":80"
		}
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "https" {
		tc := &tls.Config{}
		if n.t.TLS != nil {
			tc = n.t.TLS.Clone()
		}
		tc.ServerName = u.Hostname()
		tc.NextProtos = []string{"http/1.1"}
		tconn := tls.Client(conn, tc)
		if err := tconn.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, err
		}
		conn = tconn
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	keyb := make([]byte, 16)
	_, _ = rand.Read(keyb)
	key := base64.StdEncoding.EncodeToString(keyb)
	req, _ := http.NewRequest("GET", "http://"+u.Host+n.path, nil)
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Sec-WebSocket-Key", key)
	req.Header.Set("Sec-WebSocket-Version", "13")
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, err
	}
	r := bufio.NewReader(conn)
	resp, err := http.ReadResponse(r, req)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		conn.Close()
		return nil, fmt.Errorf("websocket upgrade refused: %s (is this TrueNAS 25.04 or later?)", resp.Status)
	}
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]) {
		conn.Close()
		return nil, errors.New("websocket upgrade: bad accept key")
	}
	return &rpc{conn: conn, r: r}, nil
}

func (c *rpc) call(method string, params []any, out any) error {
	c.id++
	if params == nil {
		params = []any{}
	}
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method, "params": params})
	if err := writeFrame(c.conn, 1, b); err != nil {
		return err
	}
	for {
		msg, err := c.readMessage()
		if err != nil {
			return err
		}
		var resp struct {
			ID     *int            `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
				Data    struct {
					Reason string `json:"reason"`
				} `json:"data"`
			} `json:"error"`
		}
		if json.Unmarshal(msg, &resp) != nil || resp.ID == nil || *resp.ID != c.id {
			continue // a notification, or an answer to something else
		}
		if resp.Error != nil {
			m := resp.Error.Data.Reason
			if m == "" {
				m = resp.Error.Message
			}
			return errors.New(clip(m, 300))
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(resp.Result, out)
	}
}

// readMessage reads one whole text message, answering pings on the way.
func (c *rpc) readMessage() ([]byte, error) {
	var msg []byte
	for {
		var h [2]byte
		if _, err := io.ReadFull(c.r, h[:]); err != nil {
			return nil, err
		}
		fin, op := h[0]&0x80 != 0, h[0]&0x0f
		n := uint64(h[1] & 0x7f)
		switch n {
		case 126:
			var b [2]byte
			if _, err := io.ReadFull(c.r, b[:]); err != nil {
				return nil, err
			}
			n = uint64(binary.BigEndian.Uint16(b[:]))
		case 127:
			var b [8]byte
			if _, err := io.ReadFull(c.r, b[:]); err != nil {
				return nil, err
			}
			n = binary.BigEndian.Uint64(b[:])
		}
		if n > 16<<20 || uint64(len(msg))+n > 16<<20 {
			return nil, errors.New("message too large")
		}
		var mask [4]byte
		masked := h[1]&0x80 != 0
		if masked {
			if _, err := io.ReadFull(c.r, mask[:]); err != nil {
				return nil, err
			}
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(c.r, payload); err != nil {
			return nil, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
		switch op {
		case 8:
			return nil, errors.New("the server closed the connection")
		case 9:
			if err := writeFrame(c.conn, 10, payload); err != nil {
				return nil, err
			}
			continue
		case 10:
			continue
		case 0, 1, 2:
			msg = append(msg, payload...)
			if fin {
				return msg, nil
			}
		}
	}
}

// writeFrame sends one masked frame, as a client must.
func writeFrame(w io.Writer, op byte, payload []byte) error {
	hdr := []byte{0x80 | op}
	switch n := len(payload); {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n < 1<<16:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 0x80|127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	hdr = append(hdr, mask[:]...)
	out := make([]byte, len(payload))
	for i := range payload {
		out[i] = payload[i] ^ mask[i%4]
	}
	_, err := w.Write(append(hdr, out...))
	return err
}

type tnPool struct {
	Name      string `json:"name"`
	Status    string `json:"status"`
	Healthy   bool   `json:"healthy"`
	Size      int64  `json:"size"`
	Allocated int64  `json:"allocated"`
	Free      int64  `json:"free"`
	Scan      *struct {
		Function string `json:"function"`
		State    string `json:"state"`
		Errors   int    `json:"errors"`
		EndTime  any    `json:"end_time"`
	} `json:"scan"`
}

func (n *truenas) pools(ctx context.Context) ([]tnPool, error) {
	var ps []tnPool
	err := n.session(ctx, func(call func(string, []any, any) error) error { return call("pool.query", nil, &ps) })
	sort.Slice(ps, func(i, j int) bool { return ps[i].Name < ps[j].Name })
	return ps, err
}

func poolView(p tnPool) map[string]any {
	m := map[string]any{"pool": p.Name, "status": p.Status, "healthy": p.Healthy}
	if p.Size > 0 {
		m["used_percent"] = pct(p.Allocated, p.Size)
		m["size_tb"] = round1(float64(p.Size) / (1 << 40))
		m["free_tb"] = round1(float64(p.Free) / (1 << 40))
	}
	if p.Scan != nil && p.Scan.Function != "" {
		m["last_scan"] = map[string]any{"type": strings.ToLower(p.Scan.Function), "state": strings.ToLower(p.Scan.State), "errors": p.Scan.Errors, "ended": tnTime(p.Scan.EndTime)}
	}
	return m
}

type tnAlert struct {
	UUID      string `json:"uuid"`
	Level     string `json:"level"`
	Klass     string `json:"klass"`
	Formatted string `json:"formatted"`
	Dismissed bool   `json:"dismissed"`
	Datetime  any    `json:"datetime"`
}

func (n *truenas) alerts(ctx context.Context) ([]tnAlert, error) {
	var as []tnAlert
	err := n.session(ctx, func(call func(string, []any, any) error) error { return call("alert.list", nil, &as) })
	out := as[:0]
	for _, a := range as {
		if !a.Dismissed {
			out = append(out, a)
		}
	}
	return out, err
}

func alertView(a tnAlert) map[string]any {
	return map[string]any{"level": strings.ToLower(a.Level), "kind": a.Klass, "message": clip(a.Formatted, 600), "since": tnTime(a.Datetime)}
}

// tnTime reads TrueNAS's {"$date": millis} timestamps.
func tnTime(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	ms, ok := m["$date"].(float64)
	if !ok {
		return ""
	}
	return time.UnixMilli(int64(ms)).UTC().Format(time.RFC3339)
}

// alertIsProblem leaves out the informational ones (an update is
// available, a reboot finished).
func alertIsProblem(a tnAlert) bool {
	switch strings.ToUpper(a.Level) {
	case "INFO", "NOTICE":
		return false
	}
	return true
}

func (n *truenas) system(ctx context.Context) (map[string]any, error) {
	var info struct {
		Version  string  `json:"version"`
		Hostname string  `json:"hostname"`
		Uptime   float64 `json:"uptime_seconds"`
	}
	err := n.session(ctx, func(call func(string, []any, any) error) error { return call("system.info", nil, &info) })
	if err != nil {
		return nil, err
	}
	return map[string]any{"hostname": info.Hostname, "version": info.Version, "uptime": (time.Duration(info.Uptime) * time.Second).String()}, nil
}

// tnApp is one TrueNAS app (25.04+: Docker-based apps).
type tnApp struct {
	Name             string `json:"name"`
	State            string `json:"state"` // RUNNING, DEPLOYING, STOPPED, STOPPING, CRASHED
	Version          string `json:"version"`
	HumanVersion     string `json:"human_version"`
	UpgradeAvailable bool   `json:"upgrade_available"`
	CustomApp        bool   `json:"custom_app"`
}

func (n *truenas) apps(ctx context.Context) ([]tnApp, error) {
	var as []tnApp
	err := n.session(ctx, func(call func(string, []any, any) error) error { return call("app.query", nil, &as) })
	sort.Slice(as, func(i, j int) bool { return as[i].Name < as[j].Name })
	return as, err
}

func appView(a tnApp) map[string]any {
	m := map[string]any{"app": a.Name, "state": strings.ToLower(a.State), "version": a.HumanVersion}
	if a.UpgradeAvailable {
		m["upgrade_available"] = true
	}
	if a.CustomApp {
		m["custom"] = true
	}
	return m
}

var appNameRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$`)

// appAction starts, stops or redeploys an app. TrueNAS runs it as a job;
// this returns once the job is accepted.
func (n *truenas) appAction(ctx context.Context, name, action string) error {
	switch action {
	case "start", "stop", "redeploy":
	default:
		return errors.New("action must be start, stop or redeploy")
	}
	name = strings.TrimSpace(name)
	if !appNameRE.MatchString(name) {
		return fmt.Errorf("%q isn't an app name", name)
	}
	return n.session(ctx, func(call func(string, []any, any) error) error {
		var found []tnApp
		if err := call("app.query", []any{[]any{[]any{"name", "=", name}}}, &found); err != nil {
			return err
		}
		if len(found) == 0 {
			return fmt.Errorf("no TrueNAS app called %q", name)
		}
		var job any
		return call("app."+action, []any{name}, &job)
	})
}
