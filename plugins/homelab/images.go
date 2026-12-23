package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// registry asks image registries (Docker Hub, ghcr.io, ...) what a tag
// points at now, without signing in: only public images can be checked.
type registry struct {
	client *http.Client
	scheme string // https; tests use http
	github string

	mu    sync.Mutex
	cache map[string]cachedDigest
}

type cachedDigest struct {
	digest string
	at     time.Time
}

const digestCacheFor = 6 * time.Hour

func newRegistry() *registry {
	// The internet, not the lab: a proxy from the environment is fine here.
	return &registry{client: &http.Client{Timeout: 20 * time.Second}, scheme: "https", github: "https://api.github.com", cache: map[string]cachedDigest{}}
}

type imageRef struct {
	Host string // registry-1.docker.io, ghcr.io, ...
	Repo string // library/nginx
	Tag  string
	Name string // as Docker's pull wants it, without the tag
}

func (r imageRef) String() string { return r.Name + ":" + r.Tag }

var repoRE = regexp.MustCompile(`^[a-z0-9]+([._/-]+[a-z0-9]+)*$`)
var tagRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

func parseImage(s string) (imageRef, error) {
	if strings.Contains(s, "@") {
		return imageRef{}, errors.New("it's pinned to a digest, so it never changes by itself")
	}
	if strings.HasPrefix(s, "sha256:") || s == "" {
		return imageRef{}, errors.New("it runs an untagged image")
	}
	r := imageRef{Tag: "latest", Name: s}
	if i := strings.LastIndex(s, ":"); i > strings.LastIndex(s, "/") {
		r.Name, r.Tag = s[:i], s[i+1:]
	}
	host, rest, ok := strings.Cut(r.Name, "/")
	if ok && (strings.ContainsAny(host, ".:") || host == "localhost") {
		r.Host, r.Repo = host, rest
	} else {
		r.Host, r.Repo = "docker.io", r.Name
	}
	if r.Host == "docker.io" || r.Host == "index.docker.io" {
		r.Host = "registry-1.docker.io"
		if !strings.Contains(r.Repo, "/") {
			r.Repo = "library/" + r.Repo
		}
	}
	if !repoRE.MatchString(r.Repo) || !tagRE.MatchString(r.Tag) {
		return r, fmt.Errorf("%q isn't an image name", clip(s, 100))
	}
	return r, nil
}

const manifestTypes = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"

var challengeRE = regexp.MustCompile(`(realm|service|scope)="([^"]*)"`)

func (g *registry) get(ctx context.Context, method string, r imageRef, path string) (*http.Response, error) {
	u := g.scheme + "://" + r.Host + "/v2/" + r.Repo + path
	try := func(token string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", manifestTypes)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return g.client.Do(req)
	}
	resp, err := try("")
	if err != nil {
		return nil, fmt.Errorf("the registry %s: %s", r.Host, reason(scrubErr(err)))
	}
	if resp.StatusCode == http.StatusUnauthorized {
		resp.Body.Close()
		token, err := g.token(ctx, resp.Header.Get("WWW-Authenticate"))
		if err != nil {
			return nil, err
		}
		if resp, err = try(token); err != nil {
			return nil, fmt.Errorf("the registry %s: %s", r.Host, reason(scrubErr(err)))
		}
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
			return nil, fmt.Errorf("%s doesn't show %s to the public (private, or gone)", r.Host, r)
		case http.StatusTooManyRequests:
			return nil, fmt.Errorf("%s says it was asked too often; try later", r.Host)
		}
		return nil, fmt.Errorf("the registry %s answered %s", r.Host, resp.Status)
	}
	return resp, nil
}

// token gets the anonymous token a public registry wants.
func (g *registry) token(ctx context.Context, challenge string) (string, error) {
	p := map[string]string{}
	for _, m := range challengeRE.FindAllStringSubmatch(challenge, -1) {
		p[m[1]] = m[2]
	}
	u, err := url.Parse(p["realm"])
	if err != nil || u.Scheme != g.scheme || u.Host == "" {
		return "", errors.New("the registry wants a sign-in this plugin doesn't do")
	}
	q := u.Query()
	for _, k := range []string{"service", "scope"} {
		if p[k] != "" {
			q.Set(k, p[k])
		}
	}
	u.RawQuery = q.Encode()
	var t struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := g.json(ctx, u.String(), &t); err != nil {
		return "", errors.New("the registry didn't give a public token (a private image?)")
	}
	if t.Token == "" {
		t.Token = t.AccessToken
	}
	return t.Token, nil
}

func (g *registry) json(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "thicket-homelab")
	resp, err := g.client.Do(req)
	if err != nil {
		return scrubErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(out)
}

// digest is what the tag points at now.
func (g *registry) digest(ctx context.Context, r imageRef, fresh bool) (string, error) {
	key := r.Host + "/" + r.Repo + ":" + r.Tag
	g.mu.Lock()
	c, ok := g.cache[key]
	g.mu.Unlock()
	if ok && !fresh && time.Since(c.at) < digestCacheFor {
		return c.digest, nil
	}
	resp, err := g.get(ctx, "HEAD", r, "/manifests/"+r.Tag)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	d := resp.Header.Get("Docker-Content-Digest")
	if !strings.HasPrefix(d, "sha256:") {
		return "", fmt.Errorf("the registry %s didn't say what %s is", r.Host, r)
	}
	g.mu.Lock()
	g.cache[key] = cachedDigest{d, time.Now()}
	g.mu.Unlock()
	return d, nil
}

type imageMeta struct {
	Version string `json:"version,omitempty"`
	Source  string `json:"source,omitempty"`
	Created string `json:"created,omitempty"`

	config map[string]any // the image's defaults
}

func metaFrom(created string, labels map[string]string) imageMeta {
	m := imageMeta{Created: created, Version: clip(labels["org.opencontainers.image.version"], 80), Source: clip(labels["org.opencontainers.image.source"], 200)}
	return m
}

// meta reads the labels of an image in the registry, for one platform.
func (g *registry) meta(ctx context.Context, r imageRef, digest, os, arch, variant string) (imageMeta, error) {
	type desc struct {
		Digest   string `json:"digest"`
		Platform *struct {
			OS           string `json:"os"`
			Architecture string `json:"architecture"`
			Variant      string `json:"variant"`
		} `json:"platform"`
	}
	for range 2 { // an index, then the platform's manifest
		resp, err := g.get(ctx, "GET", r, "/manifests/"+digest)
		if err != nil {
			return imageMeta{}, err
		}
		var m struct {
			Manifests []desc `json:"manifests"`
			Config    desc   `json:"config"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&m)
		resp.Body.Close()
		if err != nil {
			return imageMeta{}, err
		}
		if m.Config.Digest != "" {
			resp, err := g.get(ctx, "GET", r, "/blobs/"+m.Config.Digest)
			if err != nil {
				return imageMeta{}, err
			}
			defer resp.Body.Close()
			var c struct {
				Created string         `json:"created"`
				Config  map[string]any `json:"config"`
			}
			if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&c); err != nil {
				return imageMeta{}, err
			}
			m := metaFrom(c.Created, dockerImage{Config: c.Config}.labels())
			m.config = c.Config
			return m, nil
		}
		digest = ""
		for _, d := range m.Manifests {
			if d.Platform != nil && d.Platform.OS == os && d.Platform.Architecture == arch && (digest == "" || d.Platform.Variant == variant) {
				digest = d.Digest
			}
		}
		if digest == "" {
			return imageMeta{}, fmt.Errorf("the new image isn't built for %s/%s", os, arch)
		}
	}
	return imageMeta{}, errors.New("the image's manifest is nested too deeply")
}

var githubRE = regexp.MustCompile(`^https?://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+?)(\.git)?(/.*)?$`)

type release struct {
	Tag       string `json:"tag"`
	Published string `json:"published"`
	Notes     string `json:"notes"`
}

// releases is what a project on GitHub released after a time, newest
// first.
func (g *registry) releases(ctx context.Context, source, after string) ([]release, error) {
	m := githubRE.FindStringSubmatch(source)
	if m == nil {
		return nil, errors.New("the image doesn't name a GitHub project, so its release notes weren't found")
	}
	var rs []struct {
		TagName     string `json:"tag_name"`
		Body        string `json:"body"`
		PublishedAt string `json:"published_at"`
		Draft       bool   `json:"draft"`
	}
	if err := g.json(ctx, fmt.Sprintf("%s/repos/%s/%s/releases?per_page=15", g.github, m[1], m[2]), &rs); err != nil {
		return nil, fmt.Errorf("couldn't read the releases of %s/%s: %v", m[1], m[2], err)
	}
	since, _ := time.Parse(time.RFC3339, after)
	out := []release{}
	for _, r := range rs {
		at, err := time.Parse(time.RFC3339, r.PublishedAt)
		// An image is often built a little before its release is published.
		if r.Draft || err != nil || !since.IsZero() && at.Before(since.Add(-24*time.Hour)) {
			continue
		}
		out = append(out, release{r.TagName, r.PublishedAt, clip(r.Body, 1500)})
		if len(out) == 6 {
			break
		}
	}
	return out, nil
}
