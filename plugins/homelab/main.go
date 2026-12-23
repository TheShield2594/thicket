// Command homelab is Thicket's homelab plugin: an MCP server that lets
// the bot see and look after Docker hosts, a Proxmox VE cluster and a
// TrueNAS server. It reads from all of them freely; anything that
// changes something (restarting a container, starting a VM) is a
// separate tool that asks the person first. See docs/homelab.md.
package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

var version = "0.1.0"

func main() {
	addr := env("HOMELAB_ADDR", ":7075")
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		log.Printf("homelab: configuration problems: %v", err)
	}
	l := newLab(cfg, err)
	log.Printf("homelab plugin %s listening on %s: %d docker host(s), proxmox %v, truenas %v, portainer %v",
		version, addr, len(cfg.Docker), cfg.Proxmox != nil, cfg.TrueNAS != nil, cfg.Portainer != nil)
	s := &server{tokenFile: env("HOMELAB_TOKEN_FILE", "/plugin-auth/token"), lab: l}
	log.Fatal(http.ListenAndServe(addr, s.handler()))
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

type server struct {
	tokenFile string
	lab       *lab
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	mux.HandleFunc("POST /mcp", s.mcp)
	return mux
}

func (s *server) authorized(r *http.Request) bool {
	b, err := os.ReadFile(s.tokenFile)
	want := strings.TrimSpace(string(b))
	if err != nil || len(want) < 32 {
		return false
	}
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func (s *server) mcp(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var req request
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if len(req.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	result, err := s.answer(r.Context(), req)
	w.Header().Set("Content-Type", "application/json")
	resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
	if err != nil {
		resp["error"] = map[string]any{"code": -32601, "message": err.Error()}
	} else {
		resp["result"] = result
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *server) answer(ctx context.Context, req request) (any, error) {
	switch req.Method {
	case "initialize":
		return map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "thicket-homelab", "version": version},
		}, nil
	case "tools/list":
		var list []any
		for _, t := range s.tools() {
			list = append(list, t.describe())
		}
		return map[string]any{"tools": list}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, errors.New("bad params")
		}
		for _, t := range s.tools() {
			if t.name == p.Name {
				var args map[string]any
				if len(p.Arguments) > 0 {
					if err := json.Unmarshal(p.Arguments, &args); err != nil {
						return toolError("arguments must be an object"), nil
					}
				}
				ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
				defer cancel()
				out, err := t.run(ctx, argReader(args))
				if err != nil {
					return toolError(err.Error()), nil
				}
				return map[string]any{"content": []any{map[string]any{"type": "text", "text": out}}}, nil
			}
		}
		return toolError("unknown tool " + p.Name), nil
	case "ping":
		return map[string]any{}, nil
	}
	return nil, fmt.Errorf("method %s not found", req.Method)
}

func toolError(msg string) map[string]any {
	return map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": msg}}}
}

// argReader reads a tool's arguments leniently: models send numbers as
// strings and the other way round.
type argReader map[string]any

func (a argReader) str(k string) string {
	switch v := a[k].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return fmt.Sprint(v)
	}
	return ""
}

func (a argReader) num(k string, def, lo, hi int) int {
	n := def
	switch v := a[k].(type) {
	case float64:
		n = int(v)
	case string:
		fmt.Sscan(v, &n)
	}
	return min(max(n, lo), hi)
}

func (a argReader) yes(k string) bool {
	if b, ok := a[k].(bool); ok {
		return b
	}
	return truthy(a.str(k))
}

func asJSON(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", " ")
	return string(b), err
}
