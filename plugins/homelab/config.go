package main

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// config is what the plugin watches, read from its environment once at
// start. Keys and tokens stay in this container: Thicket and its model
// never see them, and no tool returns them.
type config struct {
	Docker      []dockerHost
	Proxmox     *apiTarget
	TrueNAS     *apiTarget
	Portainer   *apiTarget
	WarnPercent float64 // storage at or above this is an issue
	ReadOnly    bool    // no tools that change anything are offered
	Checks      []checkTarget
	Depends     depGraph
	Ignore      []string // issue ids, * allowed, that are never reported
	// Restore drills (drill.go) are off unless switched on: they need a
	// token that may create and delete guests.
	Drills       bool
	DrillStorage string // where drills restore to
	DrillPool    string // the Proxmox pool drills live in, to keep that token to it
}

// apiTarget is one Proxmox or TrueNAS server.
type apiTarget struct {
	URL    string
	Secret string // Proxmox: user@realm!tokenid=uuid; TrueNAS, Portainer: an API key
	TLS    *tls.Config
}

type dockerHost struct {
	Name string
	URL  string // http(s)://host:port, or unix:///path/to/docker.sock
}

func loadConfig(getenv func(string) string) (*config, error) {
	c := &config{WarnPercent: 85}
	var problems []string
	if v := strings.TrimSpace(getenv("HOMELAB_DOCKER_HOSTS")); v != "" {
		hosts, err := parseDockerHosts(v)
		if err != nil {
			problems = append(problems, err.Error())
		}
		c.Docker = hosts
	}
	for _, t := range []struct {
		name, secretVar string
		dst             **apiTarget
	}{
		{"PROXMOX", "TOKEN", &c.Proxmox},
		{"TRUENAS", "API_KEY", &c.TrueNAS},
		{"PORTAINER", "API_KEY", &c.Portainer},
	} {
		url := strings.TrimRight(strings.TrimSpace(getenv("HOMELAB_"+t.name+"_URL")), "/")
		if url == "" {
			continue
		}
		if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
			problems = append(problems, "HOMELAB_"+t.name+"_URL must start with https:// or http://")
			continue
		}
		secret, err := secretFrom(getenv, "HOMELAB_"+t.name+"_"+t.secretVar)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		if secret == "" {
			problems = append(problems, "HOMELAB_"+t.name+"_URL is set but HOMELAB_"+t.name+"_"+t.secretVar+" (or _FILE) is not")
			continue
		}
		tc, err := tlsFor(getenv("HOMELAB_"+t.name+"_FINGERPRINT"), getenv("HOMELAB_"+t.name+"_INSECURE"))
		if err != nil {
			problems = append(problems, "HOMELAB_"+t.name+"_FINGERPRINT: "+err.Error())
			continue
		}
		*t.dst = &apiTarget{URL: url, Secret: secret, TLS: tc}
	}
	if v := strings.TrimSpace(getenv("HOMELAB_STORAGE_WARN_PERCENT")); v != "" {
		p, err := strconv.ParseFloat(strings.TrimSuffix(v, "%"), 64)
		if err != nil || p <= 0 || p > 100 {
			problems = append(problems, "HOMELAB_STORAGE_WARN_PERCENT must be a number from 1 to 100")
		} else {
			c.WarnPercent = p
		}
	}
	c.ReadOnly = truthy(getenv("HOMELAB_READ_ONLY"))
	var err error
	if c.Checks, err = parseChecks(getenv("HOMELAB_CHECKS")); err != nil {
		problems = append(problems, err.Error())
	}
	if c.Depends, err = parseDepends(getenv("HOMELAB_DEPENDS")); err != nil {
		problems = append(problems, err.Error())
	}
	c.Ignore = splitList(getenv("HOMELAB_IGNORE"))
	c.Drills = truthy(getenv("HOMELAB_RESTORE_DRILLS"))
	c.DrillStorage = strings.TrimSpace(getenv("HOMELAB_DRILL_STORAGE"))
	c.DrillPool = strings.TrimSpace(getenv("HOMELAB_DRILL_POOL"))
	if len(problems) > 0 {
		return c, errors.New(strings.Join(problems, "; "))
	}
	return c, nil
}

// parseDockerHosts reads "name=url, name2=url2". A bare URL is named
// after its host.
func parseDockerHosts(v string) ([]dockerHost, error) {
	var out []dockerHost
	seen := map[string]bool{}
	for _, part := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '\n' || r == ' ' }) {
		name, url, ok := strings.Cut(part, "=")
		if !ok {
			url, name = part, ""
		}
		url = strings.TrimSpace(url)
		switch {
		case strings.HasPrefix(url, "tcp://"):
			url = "http://" + strings.TrimPrefix(url, "tcp://")
		case strings.HasPrefix(url, "http://"), strings.HasPrefix(url, "https://"), strings.HasPrefix(url, "unix://"):
		default:
			return out, fmt.Errorf("HOMELAB_DOCKER_HOSTS: %q is not a tcp://, http(s):// or unix:// address", url)
		}
		url = strings.TrimRight(url, "/")
		if name = strings.TrimSpace(name); name == "" {
			name = hostOf(url)
		}
		if seen[name] {
			return out, fmt.Errorf("HOMELAB_DOCKER_HOSTS: the name %q is used twice", name)
		}
		seen[name] = true
		out = append(out, dockerHost{Name: name, URL: url})
	}
	return out, nil
}

func hostOf(url string) string {
	if strings.HasPrefix(url, "unix://") {
		return "local"
	}
	h := url[strings.Index(url, "://")+3:]
	if i := strings.IndexAny(h, ":/"); i >= 0 {
		h = h[:i]
	}
	return h
}

// secretFrom reads NAME, or the file named by NAME_FILE (Docker secrets).
func secretFrom(getenv func(string) string, name string) (string, error) {
	if f := strings.TrimSpace(getenv(name + "_FILE")); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			return "", fmt.Errorf("%s_FILE: %v", name, err)
		}
		return strings.TrimSpace(string(b)), nil
	}
	return strings.TrimSpace(getenv(name)), nil
}

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// tlsFor builds the TLS settings for a server that usually has a
// self-signed certificate. A pinned SHA-256 fingerprint of its
// certificate is checked instead of the usual chain; "insecure" skips
// checking entirely. With neither, the system's roots are used.
func tlsFor(fingerprint, insecure string) (*tls.Config, error) {
	fp := strings.ToLower(strings.NewReplacer(":", "", " ", "").Replace(strings.TrimSpace(fingerprint)))
	if fp != "" {
		want, err := hex.DecodeString(fp)
		if err != nil || len(want) != sha256.Size {
			return nil, errors.New("not a SHA-256 fingerprint (64 hex digits, colons allowed)")
		}
		return &tls.Config{
			InsecureSkipVerify: true, // replaced by the pin below
			VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
				if len(raw) == 0 {
					return errors.New("no certificate")
				}
				got := sha256.Sum256(raw[0])
				if hex.EncodeToString(got[:]) != hex.EncodeToString(want) {
					return errors.New("certificate fingerprint doesn't match the pinned one")
				}
				return nil
			},
		}, nil
	}
	if truthy(insecure) {
		return &tls.Config{InsecureSkipVerify: true}, nil
	}
	return nil, nil
}

func httpClient(tc *tls.Config) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = tc
	tr.Proxy = nil // the homelab is local; never send its keys through a proxy
	return &http.Client{Transport: tr, Timeout: 20 * time.Second}
}
