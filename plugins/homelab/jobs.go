package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// Work that takes minutes (an update, a restore drill) runs in the
// background: the tool that starts it returns its id, and homelab_job
// follows it. Jobs are in memory; a finished one is kept for a day.

type job struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"` // update or restore_drill
	Target   string    `json:"target"`
	State    string    `json:"state"` // running, ok, rolled_back or failed
	Summary  string    `json:"summary,omitempty"`
	Steps    []string  `json:"steps"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"`
	// Told: a tool has answered with how it ended, so the person knows.
	Told bool `json:"told,omitempty"`

	lock string // only one job at a time holds it
	done chan struct{}
}

const (
	jobRunning    = "running"
	jobOK         = "ok"
	jobRolledBack = "rolled_back"
	jobFailed     = "failed"

	jobKeep = 24 * time.Hour
	jobMax  = time.Hour
)

type jobs struct {
	mu   sync.Mutex
	n    int
	boot int64
	all  map[string]*job
	held map[string]int // quick actions in progress, by lock
}

func newJobs() *jobs {
	return &jobs{all: map[string]*job{}, held: map[string]int{}, boot: time.Now().Unix()}
}

// jobLog is what a running job writes its steps to.
type jobLog func(format string, args ...any)

// start runs work in the background. work returns the end state and a
// line that says how it went.
func (j *jobs) start(kind, target, lock string, work func(ctx context.Context, log jobLog) (state, summary string)) (job, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.held[lock] > 0 {
		return job{}, errors.New("a container there is being started or stopped right now; try again in a moment")
	}
	for id, x := range j.all {
		if x.State == jobRunning && x.lock == lock {
			return job{}, fmt.Errorf("a job is already running there (%s: %s %s); wait for it", x.ID, x.Kind, x.Target)
		}
		if x.State != jobRunning && time.Since(x.Finished) > jobKeep {
			delete(j.all, id)
		}
	}
	j.n++
	x := &job{ID: fmt.Sprintf("%x-%d", j.boot, j.n), Kind: kind, Target: target, State: jobRunning, Steps: []string{},
		Started: time.Now().UTC(), lock: lock, done: make(chan struct{})}
	j.all[x.ID] = x
	log := func(format string, args ...any) {
		j.mu.Lock()
		x.Steps = append(x.Steps, clip(fmt.Sprintf(format, args...), 500))
		j.mu.Unlock()
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), jobMax)
		defer cancel()
		state, summary := jobFailed, "it crashed"
		defer func() {
			if p := recover(); p != nil {
				summary = fmt.Sprintf("it crashed: %v", p)
			}
			j.mu.Lock()
			x.State, x.Summary, x.Finished = state, summary, time.Now().UTC()
			j.mu.Unlock()
			close(x.done)
		}()
		state, summary = work(ctx, log)
	}()
	return x.copy(), nil
}

// copy is safe to use without the lock. Call it with the lock held.
func (x *job) copy() job {
	c := *x
	c.Steps = append([]string{}, x.Steps...)
	return c
}

// wait returns a job once it ends, or as it is after d.
func (j *jobs) wait(ctx context.Context, id string, d time.Duration) (job, error) {
	j.mu.Lock()
	x := j.all[id]
	j.mu.Unlock()
	if x == nil {
		return job{}, errors.New("no such job (jobs are forgotten after a day, or when the plugin restarts)")
	}
	select {
	case <-x.done:
	case <-ctx.Done():
	case <-time.After(d):
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return x.copy(), nil
}

// errUpdating: starting or stopping containers now could undo an update,
// or its rollback.
var errUpdating = errors.New("an update is running on that Docker host, and it looks after its container itself: wait for it (homelab_job) before starting, stopping or restarting anything there")

// hold keeps jobs from starting under a lock until release is called; ok
// is false when one is running already.
func (j *jobs) hold(lock string) (release func(), ok bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, x := range j.all {
		if x.State == jobRunning && x.lock == lock {
			return nil, false
		}
	}
	j.held[lock]++
	return func() {
		j.mu.Lock()
		j.held[lock]--
		j.mu.Unlock()
	}, true
}

// on reports whether a job is running for a target.
func (j *jobs) on(target string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, x := range j.all {
		if x.State == jobRunning && x.Target == target {
			return true
		}
	}
	return false
}

func (j *jobs) told(id string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if x := j.all[id]; x != nil {
		x.Told = true
	}
}

func (j *jobs) busy(lock string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, x := range j.all {
		if x.State == jobRunning && x.lock == lock {
			return true
		}
	}
	return false
}

func (j *jobs) finished() []job {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := []job{}
	for _, x := range j.all {
		if x.State != jobRunning {
			out = append(out, x.copy())
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Finished.Before(out[b].Finished) })
	return out
}

// issues reports jobs that ended badly, for a day.
func (j *jobs) issues() []issue {
	var out []issue
	for _, x := range j.finished() {
		if x.State == jobOK || x.State == jobRolledBack && x.Told || time.Since(x.Finished) > jobKeep {
			continue
		}
		sev := "warning"
		if x.State == jobFailed && x.Kind == "update" {
			sev = "critical"
		}
		out = append(out, issue{ID: "job:" + x.ID, Source: "homelab", Severity: sev, target: "job:" + x.ID, Summary: x.Summary, Hint: "homelab_job " + x.ID + " has the steps"})
	}
	return out
}
