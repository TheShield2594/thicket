package main

import (
	"fmt"
	"sync"
	"time"
)

// recoverGuard stops the bot fixing the same thing on its own over and
// over: a container that needs a restart every few minutes has a real
// problem, and a person should look. It's in memory, so a restart of
// the plugin clears it.
type recoverGuard struct {
	mu   sync.Mutex
	runs map[string][]time.Time
	now  func() time.Time
}

const (
	recoverWindow = time.Hour
	recoverMax    = 3 // per target, per window
)

func newRecoverGuard() *recoverGuard {
	return &recoverGuard{runs: map[string][]time.Time{}, now: time.Now}
}

// allow records a recovery of key, or says why not.
func (g *recoverGuard) allow(key string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	kept := g.runs[key][:0]
	for _, t := range g.runs[key] {
		if now.Sub(t) < recoverWindow {
			kept = append(kept, t)
		}
	}
	if len(kept) >= recoverMax {
		g.runs[key] = kept
		return fmt.Errorf("already recovered %s %d times in the last hour, so it wasn't tried again: this needs a real fix. Stop, tell the person what keeps failing and what you found, and suggest the fix", key, len(kept))
	}
	g.runs[key] = append(kept, now)
	return nil
}
