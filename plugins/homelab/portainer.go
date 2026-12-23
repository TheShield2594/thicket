package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// portainer is one Portainer server (CE or BE, 2.19 or later). Each of
// its Docker environments becomes a Docker host for the docker_* tools,
// reached through Portainer's Docker proxy, and its stacks get their own
// tools. The API key stays in this container.
type portainer struct {
	t      *apiTarget
	client *http.Client

	mu     sync.Mutex
	envs   []*docker // the Docker environments, as Docker hosts
	envAt  time.Time
	envErr error
}

// envTTL is how long the list of environments is kept before it's asked
// for again.
const envTTL = 2 * time.Minute

func newPortainer(t *apiTarget) *portainer {
	return &portainer{t: t, client: httpClient(t.TLS)}
}

func (p *portainer) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.t.URL+"/api"+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("X-API-Key", p.t.Secret)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("portainer: %w", scrubErr(err))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return errors.New("portainer refused the API key (401): check HOMELAB_PORTAINER_API_KEY (My account → Access tokens)")
	case resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("portainer: the API key's user isn't allowed to %s %s (403)", method, strings.SplitN(path, "?", 2)[0])
	case resp.StatusCode >= 300:
		var e struct {
			Message string `json:"message"`
			Details string `json:"details"`
		}
		_ = json.Unmarshal(b, &e)
		msg := strings.TrimSpace(e.Message + ": " + e.Details)
		if e.Message == "" {
			msg = resp.Status
		}
		return fmt.Errorf("portainer: %s", clip(msg, 300))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("portainer: unexpected answer: %v", err)
	}
	return nil
}

type ptEndpoint struct {
	ID     int    `json:"Id"`
	Name   string `json:"Name"`
	Type   int    `json:"Type"`   // 1 Docker, 2 agent, 4 edge agent; 3, 5-7 are Azure and Kubernetes
	Status int    `json:"Status"` // 1 up, 2 down
	URL    string `json:"URL"`
}

func (e ptEndpoint) isDocker() bool { return e.Type == 1 || e.Type == 2 || e.Type == 4 }

func (p *portainer) endpoints(ctx context.Context) ([]ptEndpoint, error) {
	var es []ptEndpoint
	if err := p.do(ctx, "GET", "/endpoints", nil, &es); err != nil {
		return nil, err
	}
	sort.Slice(es, func(i, j int) bool { return es[i].ID < es[j].ID })
	return es, nil
}

// dockers returns Portainer's Docker environments as Docker hosts, from
// a short cache. taken is the names already used by hosts set up
// directly: a clash gets a "portainer-" prefix.
func (p *portainer) dockers(ctx context.Context, taken map[string]bool) ([]*docker, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Since(p.envAt) < envTTL {
		return p.envs, p.envErr
	}
	es, err := p.endpoints(ctx)
	p.envAt = time.Now()
	if err != nil {
		p.envErr = err
		return p.envs, err // keep the last good list
	}
	var out []*docker
	for _, e := range es {
		if !e.isDocker() {
			continue
		}
		name := hostSlug(e.Name)
		if taken[name] {
			name = "portainer-" + name
		}
		d := &docker{host: dockerHost{Name: name, URL: p.t.URL}, base: fmt.Sprintf("%s/api/endpoints/%d/docker", p.t.URL, e.ID),
			client: p.client, apiKey: p.t.Secret, via: "portainer"}
		out = append(out, d)
	}
	p.envs, p.envErr = out, nil
	return out, nil
}

// cached is the last list of environments, without asking Portainer.
func (p *portainer) cached() []*docker {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.envs
}

var slugRE = regexp.MustCompile(`[^a-z0-9._-]+`)

func hostSlug(s string) string {
	s = strings.Trim(slugRE.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "-"), "-")
	if s == "" {
		return "env"
	}
	return s
}

type ptStack struct {
	ID         int    `json:"Id"`
	Name       string `json:"Name"`
	Type       int    `json:"Type"`   // 1 swarm, 2 compose, 3 kubernetes
	Status     int    `json:"Status"` // 1 active, 2 inactive
	EndpointID int    `json:"EndpointId"`
	Env        []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"Env"`
	GitConfig *struct {
		URL            string `json:"URL"`
		ReferenceName  string `json:"ReferenceName"`
		ConfigFilePath string `json:"ConfigFilePath"`
	} `json:"GitConfig"`
	UpdateDate int64  `json:"UpdateDate"`
	UpdatedBy  string `json:"UpdatedBy"`
	AutoUpdate any    `json:"AutoUpdate"`
}

func (p *portainer) stacks(ctx context.Context) ([]ptStack, error) {
	var ss []ptStack
	if err := p.do(ctx, "GET", "/stacks", nil, &ss); err != nil {
		return nil, err
	}
	sort.Slice(ss, func(i, j int) bool { return ss[i].Name < ss[j].Name })
	return ss, nil
}

func (p *portainer) envName(ctx context.Context, id int) string {
	es, err := p.endpoints(ctx)
	if err == nil {
		for _, e := range es {
			if e.ID == id {
				return e.Name
			}
		}
	}
	return fmt.Sprint(id)
}

func stackView(s ptStack, envs map[int]string) map[string]any {
	kind := map[int]string{1: "swarm", 2: "compose", 3: "kubernetes"}[s.Type]
	status := map[int]string{1: "active", 2: "inactive"}[s.Status]
	m := map[string]any{"id": s.ID, "name": s.Name, "type": kind, "status": status, "environment": envs[s.EndpointID]}
	if s.GitConfig != nil {
		m["git"] = map[string]any{"repo": s.GitConfig.URL, "ref": s.GitConfig.ReferenceName, "file": s.GitConfig.ConfigFilePath}
	}
	if s.UpdateDate > 0 {
		m["updated"] = time.Unix(s.UpdateDate, 0).UTC().Format(time.RFC3339)
	}
	var names []string
	for _, e := range s.Env {
		names = append(names, e.Name)
	}
	if names != nil {
		m["env_names"] = names // names only: values can be secrets
	}
	return m
}

func (p *portainer) findStack(ctx context.Context, ref string) (ptStack, error) {
	ref = strings.TrimSpace(ref)
	ss, err := p.stacks(ctx)
	if err != nil {
		return ptStack{}, err
	}
	var match []ptStack
	for _, s := range ss {
		if fmt.Sprint(s.ID) == ref || strings.EqualFold(s.Name, ref) {
			match = append(match, s)
		}
	}
	switch len(match) {
	case 0:
		return ptStack{}, fmt.Errorf("no stack %q in Portainer", ref)
	case 1:
		return match[0], nil
	}
	return ptStack{}, fmt.Errorf("%q matches more than one stack: use its id", ref)
}

// secretLine matches compose lines whose value is likely a secret.
var secretLine = regexp.MustCompile(`(?i)^(\s*-?\s*"?[A-Z0-9_.-]*(PASS|PASSWORD|SECRET|TOKEN|API_?KEY|PRIVATE_?KEY|CREDENTIALS?)[A-Z0-9_.-]*"?\s*[:=]\s*)(.+)$`)

// redactCompose hides values that look like secrets in a compose file.
func redactCompose(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if m := secretLine.FindStringSubmatch(l); m != nil && !varRef.MatchString(strings.TrimSpace(m[3])) {
			lines[i] = m[1] + "[hidden]"
		}
	}
	// A NUL, which YAML can't hold, keeps the addresses of a list apart.
	s = nextURL.ReplaceAllString(strings.Join(lines, "\n"), "$1\x00$2")
	// Before the addresses: a ?password=a@b in one would end it at the wrong
	// @. But the match may itself sit in an address's password, so the @ stays
	// until those are done, marked by a \x01.
	s = secretParam.ReplaceAllStringFunc(s, func(p string) string {
		m := secretParam.FindStringSubmatch(p)
		v := m[2]
		if n := len(v); n > 1 && (v[0] == '"' || v[0] == '\'') && v[n-1] == v[0] {
			v = v[1 : n-1]
		}
		if varRef.MatchString(v) {
			return p
		}
		if strings.Contains(v, "@") {
			return m[1] + "[hidden]@\x01" + m[3]
		}
		return m[1] + "[hidden]" + m[3]
	})
	s = urlUser.ReplaceAllStringFunc(s, func(u string) string {
		user, pw, both := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(u, "://"), "@"), ":")
		if len(user) >= 16 && !varRef.MatchString(user) { // may be a token
			user = "[hidden]"
		}
		if !both {
			return "://" + user + "@"
		}
		if !varRef.MatchString(pw) {
			pw = "[hidden]"
		}
		return "://" + user + ":" + pw + "@"
	})
	s = bareUser.ReplaceAllStringFunc(s, func(u string) string {
		m := bareUser.FindStringSubmatch(u)
		if m[3] != "" || varRef.MatchString(m[2]) {
			return u
		}
		return m[1] + ":[hidden]@"
	})
	s = strings.ReplaceAll(s, "=[hidden]@\x01", "=[hidden]")
	return strings.NewReplacer("\x00", "", "\x01", "").Replace(s)
}

// varRef is a value that only names a variable. One with a default
// (${X:-secret}) holds a value itself.
var varRef = regexp.MustCompile(`^(\$\{\w+(:?\?[^}]*)?\}|\$[A-Za-z_]\w*)$`)

// urlUser matches who signs in to an address: postgres://app:pw@db. People
// put any character in a password, so it runs to the last @ before a space:
// hiding too much is better than showing part of one.
var urlUser = regexp.MustCompile(`://([^\s:/\x00]*:[^\s\x00]+|[^\s:/@\x00]+)@`)

// bareUser matches the same without a scheme, as Go's MySQL driver takes it:
// app:pw@tcp(db:3306). An image pinned by digest (app:1@sha256:...) looks
// alike, and is told apart by what follows.
var bareUser = regexp.MustCompile(`([^\s:/@"'=\x00]+):((?:[^\s/\x00]|/[^\s/\x00])[^\s\x00]*)@(sha\d+:)?`)

// secretParam matches a secret given by name inside a value: ?password=x in
// an address, --token=x in a command, Password=x in a connection string.
var secretParam = regexp.MustCompile(`(?im)([\w.-]*(?:PASS|PWD|SECRET|TOKEN|API_?KEY|PRIVATE_?KEY|CREDENTIALS?)[\w.-]*=)((?:\$\{[^}\n\x00]*\}|"[^"\n\x00]*"|'[^'\n\x00]*'|[^&\s\x00])+?)(["'\]},]*(?:[&\s\x00]|$))`)

// nextURL is where the next address of a comma-separated list starts.
var nextURL = regexp.MustCompile(`(,["']?)([A-Za-z][A-Za-z0-9+.-]*://)`)

func (p *portainer) stackFile(ctx context.Context, id int) (string, error) {
	var f struct {
		StackFileContent string `json:"StackFileContent"`
	}
	if err := p.do(ctx, "GET", fmt.Sprintf("/stacks/%d/file", id), nil, &f); err != nil {
		return "", err
	}
	return f.StackFileContent, nil
}

// stackAction starts, stops or redeploys a stack. A redeploy pulls the
// images again and keeps the stack's file and environment as they are.
func (p *portainer) stackAction(ctx context.Context, ref, action string) (ptStack, error) {
	s, err := p.findStack(ctx, ref)
	if err != nil {
		return s, err
	}
	switch action {
	case "start", "stop":
		return s, p.do(ctx, "POST", fmt.Sprintf("/stacks/%d/%s?endpointId=%d", s.ID, action, s.EndpointID), nil, nil)
	case "redeploy":
		env := []map[string]string{}
		for _, e := range s.Env {
			env = append(env, map[string]string{"name": e.Name, "value": e.Value})
		}
		if s.GitConfig != nil {
			body := map[string]any{"env": env, "prune": false, "pullImage": true, "repositoryReferenceName": s.GitConfig.ReferenceName}
			return s, p.do(ctx, "PUT", fmt.Sprintf("/stacks/%d/git/redeploy?endpointId=%d", s.ID, s.EndpointID), body, nil)
		}
		file, err := p.stackFile(ctx, s.ID)
		if err != nil {
			return s, err
		}
		body := map[string]any{"stackFileContent": file, "env": env, "prune": false, "pullImage": true}
		return s, p.do(ctx, "PUT", fmt.Sprintf("/stacks/%d?endpointId=%d", s.ID, s.EndpointID), body, nil)
	}
	return s, errors.New("action must be start, stop or redeploy")
}
