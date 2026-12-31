package mech

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// LoadAllKeys returns every key Mech itself saved, keyed by provider.
//
// Process-env keys are deliberately NOT merged: other tools leave
// OPENAI_API_KEY / ANTHROPIC_API_KEY in the user environment, and merging
// them made providers look connected in Mech when the operator never
// connected them here (the reported "keys are set" bug). A provider is
// connected only when its key sits in Mech's own DPAPI store. Unknown
// providers (a removed preset, a stale blob entry) are dropped.
func LoadAllKeys() map[ProviderID]string {
	out := make(map[ProviderID]string)
	for _, p := range AllProviders {
		if v := strings.TrimSpace(LoadKeys()[p]); v != "" {
			out[p] = v
		}
	}
	return out
}

// MaxToolRounds caps tool round-trips per run. Real project work routinely
// takes 15-30 tool calls (explore, edit several files, run checks, repair);
// the progress guard in guard.go stops repetitive loops well before this cap.
const MaxToolRounds = 32

// Approval decision sent down an approval channel.
type approval int

const (
	approved approval = iota
	denied
	// answered means the operator replied to a question the agent asked; the
	// reason carries the answer.
	answered
)

type decisionResult struct {
	decision approval
	reason   string
}

// runEntry tracks one in-flight run.
type runEntry struct {
	cancelled chan struct{}
	once      sync.Once
}

func (r *runEntry) cancel() {
	r.once.Do(func() { close(r.cancelled) })
}

func (r *runEntry) isCancelled() bool {
	select {
	case <-r.cancelled:
		return true
	default:
		return false
	}
}

// RunRegistry is the single source of truth for "what is running" and "what is
// waiting for approval", shared by every runtime.
//
// This exists because the Rust port had a real race in BOTH runtimes: work was
// spawned before being registered, so a task that finished first removed a
// key that did not exist yet, after which the parent inserted a dead entry.
// The session then looked permanently busy and could never start another run.
// One mutex and register-before-visible fixes it once for every caller.
type RunRegistry struct {
	mu        sync.Mutex
	runs      map[string]map[string]*runEntry // sessionID -> taskID -> entry
	approvals map[string]chan decisionResult  // callID -> decision
}

// NewRunRegistry returns an empty registry.
func NewRunRegistry() *RunRegistry {
	return &RunRegistry{
		runs:      make(map[string]map[string]*runEntry),
		approvals: make(map[string]chan decisionResult),
	}
}

// Register claims a task id for a session, refusing if one is already live.
// Returns the cancel channel to hand to the worker.
func (r *RunRegistry) Register(sessionID, taskID string) (chan struct{}, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runs[sessionID] == nil {
		r.runs[sessionID] = make(map[string]*runEntry)
	}
	if len(r.runs[sessionID]) > 0 {
		return nil, errors.New("a run is already active in this session")
	}
	entry := &runEntry{cancelled: make(chan struct{})}
	r.runs[sessionID][taskID] = entry
	return entry.cancelled, nil
}

// Finish clears a completed run. Safe to call more than once, and safe to call
// from the worker itself.
func (r *RunRegistry) Finish(sessionID, taskID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if tasks, ok := r.runs[sessionID]; ok {
		delete(tasks, taskID)
		if len(tasks) == 0 {
			delete(r.runs, sessionID)
		}
	}
}

// Cancel signals a run to stop.
func (r *RunRegistry) Cancel(sessionID, taskID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.runs[sessionID][taskID]
	if !ok {
		return fmt.Errorf("no run %q in session %q", taskID, sessionID)
	}
	entry.cancel()
	return nil
}

// CancelAll stops every run in a session. Used on shutdown.
func (r *RunRegistry) CancelAll() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, tasks := range r.runs {
		for _, entry := range tasks {
			entry.cancel()
		}
	}
}

// HasRun reports whether a session has any live run.
func (r *RunRegistry) HasRun(sessionID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.runs[sessionID]) > 0
}

// AskApproval registers a gate the worker blocks on, and returns the channel
// the worker waits on.
func (r *RunRegistry) AskApproval(callID string) <-chan decisionResult {
	ch := make(chan decisionResult, 1)
	r.mu.Lock()
	r.approvals[callID] = ch
	r.mu.Unlock()
	return ch
}

// Decide resolves a gate. Unknown call ids are ignored: the run may have been
// cancelled and already torn its gate down.
func (r *RunRegistry) Decide(callID string, a approval, reason string) {
	r.mu.Lock()
	ch, ok := r.approvals[callID]
	if ok {
		delete(r.approvals, callID)
	}
	r.mu.Unlock()
	if !ok {
		return
	}
	select {
	case ch <- decisionResult{decision: a, reason: reason}:
	default:
	}
}

// DropApprovals releases every gate belonging to a run that is going away, so
// a blocked worker does not wait out its full timeout after a cancellation.
func (r *RunRegistry) DropApprovals(callIDs ...string) {
	for _, id := range callIDs {
		r.Decide(id, denied, "run ended")
	}
}

// awaitApproval waits for a decision or a timeout/cancel.
func (r *RunRegistry) awaitApproval(ch <-chan decisionResult, cancelled <-chan struct{}, timeout time.Duration) (decisionResult, bool) {
	select {
	case res := <-ch:
		return res, true
	case <-cancelled:
		return decisionResult{}, false
	case <-time.After(timeout):
		return decisionResult{}, false
	}
}
