package main

import (
	"fmt"
	"regexp"
	"sync"
	"time"
)

// restartTracker finds crash loops a single look misses: a container that
// dies every few minutes says "running" at most checks. It remembers each
// container's restart count between checks. It's in memory, so after the
// plugin restarts it needs a few checks to see a loop again.
type restartTracker struct {
	mu   sync.Mutex
	seen map[string]*restartLog
	now  func() time.Time
}

type restartLog struct {
	base    int // the count when tracking started, or after it was reset
	points  []restartPoint
	looping time.Time // last seen in Docker's "restarting" state
	touched time.Time
}

type restartPoint struct {
	at    time.Time
	count int
}

const (
	loopWindow   = time.Hour
	loopRestarts = 3                // in loopWindow: a crash loop
	loopQuiet    = 30 * time.Minute // without a restart: it's over
	loopStateFor = 15 * time.Minute // after Docker last said "restarting"
)

func newRestartTracker() *restartTracker {
	return &restartTracker{seen: map[string]*restartLog{}, now: time.Now}
}

func (r *restartTracker) log(key string) *restartLog {
	l := r.seen[key]
	if l == nil {
		l = &restartLog{base: -1}
		r.seen[key] = l
	}
	l.touched = r.now()
	return l
}

// restarting notes that Docker says the container is restarting now.
func (r *restartTracker) restarting(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.log(key).looping = r.now()
}

// observe notes a running container's restart count. A count that went
// down means a person (or a recovery) started it by hand, or it was
// recreated: that's a fresh start.
func (r *restartTracker) observe(key string, count int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.log(key)
	last := l.base
	if n := len(l.points); n > 0 {
		last = l.points[n-1].count
	}
	switch {
	case last < 0 || count < last:
		l.base, l.points, l.looping = count, nil, time.Time{}
	case count > last:
		l.points = append(l.points, restartPoint{r.now(), count})
	}
}

// inLoop reports whether the container is in a crash loop.
func (r *restartTracker) inLoop(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.seen[key]
	if l == nil {
		return false
	}
	now := r.now()
	if !l.looping.IsZero() && now.Sub(l.looping) < loopStateFor {
		return true
	}
	// Points older than the window only move the baseline.
	for len(l.points) > 0 && now.Sub(l.points[0].at) > loopWindow {
		l.base = l.points[0].count
		l.points = l.points[1:]
	}
	if len(l.points) == 0 {
		return false
	}
	last := l.points[len(l.points)-1]
	return last.count-l.base >= loopRestarts && now.Sub(last.at) < loopQuiet
}

// prune forgets containers that haven't been seen for a day.
func (r *restartTracker) prune() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, l := range r.seen {
		if r.now().Sub(l.touched) > 24*time.Hour {
			delete(r.seen, k)
		}
	}
}

// recentlyStarted matches the status of a container up for less than an
// hour: only those can have restarted since the last few checks, so only
// they are inspected.
var recentlyStarted = regexp.MustCompile(`^Up (Less than|About a minute|\d+ (second|minute))`)

func restartKey(host, name string) string { return fmt.Sprintf("%s/%s", host, name) }
