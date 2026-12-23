package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Outside-in checks (HOMELAB_CHECKS): does the site actually load, does
// the name resolve, is the port open, is the certificate about to expire.
// A container can be healthy while its site is down.

type checkTarget struct {
	Name     string
	Kind     string // http, tcp or dns
	URL      string // http: the address
	Addr     string // tcp: host:port; dns: the server's host:port, or "" for the system's
	Lookup   string // dns: the name
	Insecure bool   // http: don't verify the certificate
}

type checkResult struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	OK       bool   `json:"ok"`
	Detail   string `json:"detail"`
	Millis   int64  `json:"ms"`
	CertDays *int   `json:"cert_days_left,omitempty"`
}

const (
	certWarnDays = 14
	certCritDays = 3
)

// parseChecks reads "jellyfin=https://jelly.example.com,
// ssh=tcp://10.0.0.2:22, dns=dns://10.0.0.53/example.com".
// https+insecure:// skips the certificate check.
func parseChecks(v string) ([]checkTarget, error) {
	var out []checkTarget
	seen := map[string]bool{}
	for _, part := range splitList(v) {
		name, raw, ok := strings.Cut(part, "=")
		if !ok || strings.Contains(name, "/") {
			return out, fmt.Errorf("HOMELAB_CHECKS: %q needs a name, such as jellyfin=https://jelly.example.com", clip(part, 60))
		}
		name = strings.TrimSpace(name)
		if name == "" || strings.Contains(name, ":") || seen[name] {
			return out, fmt.Errorf("HOMELAB_CHECKS: the name %q is empty, has a colon or is used twice", name)
		}
		seen[name] = true
		c := checkTarget{Name: name}
		if r, ok := strings.CutPrefix(raw, "https+insecure://"); ok {
			raw, c.Insecure = "https://"+r, true
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return out, fmt.Errorf("HOMELAB_CHECKS: %s has no valid address", name)
		}
		switch u.Scheme {
		case "http", "https":
			c.Kind, c.URL = "http", raw
		case "tcp":
			if u.Port() == "" {
				return out, fmt.Errorf("HOMELAB_CHECKS: %s needs a port, such as tcp://10.0.0.2:22", name)
			}
			c.Kind, c.Addr = "tcp", u.Host
		case "dns":
			c.Kind, c.Lookup = "dns", strings.Trim(u.Path, "/")
			c.Addr = u.Host
			if u.Port() == "" {
				c.Addr = net.JoinHostPort(u.Hostname(), "53")
			}
			if c.Lookup == "" {
				return out, fmt.Errorf("HOMELAB_CHECKS: %s needs a name to look up, such as dns://10.0.0.53/example.com", name)
			}
		default:
			return out, fmt.Errorf("HOMELAB_CHECKS: %s must be http://, https://, tcp:// or dns://", name)
		}
		out = append(out, c)
	}
	return out, nil
}

// runChecks runs every check at once, trying a failed one a second time.
func (l *lab) runChecks(ctx context.Context) []checkResult {
	out := make([]checkResult, len(l.cfg.Checks))
	var wg sync.WaitGroup
	for i, c := range l.cfg.Checks {
		wg.Go(func() {
			r := runCheck(ctx, c)
			if !r.OK && sleep(ctx, l.retryAfter) {
				r = runCheck(ctx, c)
			}
			out[i] = r
		})
	}
	wg.Wait()
	return out
}

func runCheck(ctx context.Context, c checkTarget) checkResult {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	start := time.Now()
	r := checkResult{Name: c.Name, Kind: c.Kind}
	var err error
	switch c.Kind {
	case "http":
		err = checkHTTP(ctx, c, &r)
	case "tcp":
		var conn net.Conn
		if conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", c.Addr); err == nil {
			conn.Close()
			r.Detail = "port open"
		}
	case "dns":
		res := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, c.Addr)
		}}
		var ips []string
		if ips, err = res.LookupHost(ctx, c.Lookup); err == nil {
			r.Detail = c.Lookup + " → " + strings.Join(ips, ", ")
		}
	}
	r.Millis = time.Since(start).Milliseconds()
	r.OK = err == nil
	if err != nil {
		r.Detail = reason(err)
	}
	return r
}

func checkHTTP(ctx context.Context, c checkTarget, r *checkResult) error {
	var tc *tls.Config
	if c.Insecure {
		tc = &tls.Config{InsecureSkipVerify: true}
	}
	client := httpClient(tc)
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, "GET", c.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "thicket-homelab")
	resp, err := client.Do(req)
	if err != nil {
		return scrubErr(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
		d := int(time.Until(resp.TLS.PeerCertificates[0].NotAfter).Hours() / 24)
		r.CertDays = &d
	}
	r.Detail = resp.Status
	// A login page or a refusal to strangers still means it's up.
	if resp.StatusCode >= 400 && resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
		return fmt.Errorf("it answered %s", resp.Status)
	}
	return nil
}

func (l *lab) checkIssues(ctx context.Context) []issue {
	var out []issue
	for _, r := range l.runChecks(ctx) {
		id, target := "check:"+r.Name, "check:"+r.Name
		if !r.OK {
			out = append(out, issue{ID: id + ":down", Source: "check", Severity: "critical", target: target, down: true,
				Summary: r.Name + " isn't reachable from the outside: " + r.Detail, Hint: "check the service, then its reverse proxy, DNS and certificate"})
			continue
		}
		if r.CertDays != nil && *r.CertDays <= certWarnDays {
			sev, in := "warning", fmt.Sprintf("within %d days", certWarnDays)
			if *r.CertDays <= certCritDays {
				sev, in = "critical", fmt.Sprintf("within %d days", certCritDays)
			}
			out = append(out, issue{ID: id + ":cert:" + sev, Source: "check", Severity: sev, target: target,
				Summary: "the certificate of " + r.Name + " expires " + in, Hint: "its renewal is probably failing: check the ACME client or reverse proxy logs"})
		}
	}
	return out
}

// reason puts a network error in words that stay the same from one check
// to the next (Go's own can hold a port number that changes every time).
func reason(err error) string {
	var dns *net.DNSError
	var ne net.Error
	var ca x509.UnknownAuthorityError
	var host x509.HostnameError
	var inv x509.CertificateInvalidError
	s := err.Error()
	switch {
	case errors.As(err, &inv) && inv.Reason == x509.Expired:
		return "its certificate has expired"
	case errors.As(err, &ca):
		return "its certificate isn't from a trusted authority"
	case errors.As(err, &host):
		return "its certificate is for another name"
	case errors.As(err, &dns) && dns.IsNotFound:
		return "the name " + dns.Name + " doesn't resolve"
	case errors.As(err, &dns):
		return "looking up " + dns.Name + " failed"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return "it didn't answer in time"
	case strings.Contains(s, "connection refused"):
		return "it refused the connection"
	case strings.Contains(s, "no route to host"), strings.Contains(s, "network is unreachable"):
		return "there's no route to it"
	case strings.Contains(s, "connection reset"), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "it dropped the connection"
	}
	return clip(s, 200)
}

// sleep waits d, or returns false when ctx ends first.
func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
