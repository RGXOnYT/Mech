package mech

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// MockRuntime replays fixtures for tests only. It is compiled into the test
// binary, never into the shipped app: a release has no simulated runtime and
// no way to select one.
//
// Every event it emits sets Simulated: true. That label is a trust promise —
// fixture output must never be mistaken for a real model's output.
type MockRuntime struct {
	mu       sync.RWMutex
	target   LiveTarget
	events   chan Event
	registry *RunRegistry
}

// NewMockRuntime returns a fixture runtime.
func NewMockRuntime() *MockRuntime {
	return &MockRuntime{
		target:   LiveTarget{Preset: Mock, Model: "fixtures", Effort: EffortMedium},
		events:   make(chan Event, 256),
		registry: NewRunRegistry(),
	}
}

// Subscribe implements Runtime.
func (m *MockRuntime) Subscribe() <-chan Event { return m.events }

// Label implements Runtime.
func (m *MockRuntime) Label() string { return "mock fixtures" }

// Workspace implements Runtime. Mock has no sandbox: its "tool" is a fixture,
// not a real file read, so claiming a workspace would be misleading.
func (m *MockRuntime) Workspace() string { return "" }

// Close implements Runtime.
func (m *MockRuntime) Close() { m.registry.CancelAll() }

// Target returns the mock's nominal target.
func (m *MockRuntime) Target() LiveTarget {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.target
}

// SetTarget is accepted and ignored; the mock has no models to switch.
func (m *MockRuntime) SetTarget(_ ProviderID, _ string) error { return nil }

// SetEffort updates the nominal effort.
func (m *MockRuntime) SetEffort(e Effort) {
	m.mu.Lock()
	m.target.Effort = e
	m.mu.Unlock()
}

func (m *MockRuntime) send(e Event) {
	select {
	case m.events <- e:
	default:
	}
}

// CancelRun implements Runtime.
func (m *MockRuntime) CancelRun(sessionID, taskID string) error {
	return m.registry.Cancel(sessionID, taskID)
}

// Approve implements Runtime.
func (m *MockRuntime) Approve(callID string) error {
	m.registry.Decide(callID, approved, "")
	return nil
}

// Deny implements Runtime.
func (m *MockRuntime) Deny(callID, reason string) error {
	m.registry.Decide(callID, denied, reason)
	return nil
}

// Answer implements Runtime: the mock has nobody to ask.
func (m *MockRuntime) Answer(callID, text string) error {
	m.registry.Decide(callID, answered, text)
	return nil
}

// Usage implements Runtime: the mock spends nothing.
func (m *MockRuntime) Usage(sessionID string) int { return 0 }

// StartRun implements Runtime.
func (m *MockRuntime) StartRun(sessionID, prompt string, mode Mode, _ []Turn, _ ...RunOption) (string, error) {
	taskID := NewID()
	cancelled, err := m.registry.Register(sessionID, taskID)
	if err != nil {
		return "", err
	}
	go m.run(sessionID, taskID, prompt, mode, cancelled)
	return taskID, nil
}

func (m *MockRuntime) run(sessionID, taskID, prompt string, mode Mode, cancelled chan struct{}) {
	defer m.registry.Finish(sessionID, taskID)

	m.send(Event{Kind: EvRunStarted, SessionID: sessionID, TaskID: taskID})

	summary := summarize(prompt)
	var lines []string
	var outcome RunOutcome

	if mode != ModeBuild {
		if mode == ModeAsk {
			lines = []string{
				fmt.Sprintf("Answer (SIMULATED): %s comes down to scope, ownership, and verification.", summary),
				"No tools run in ASK mode. Switch to BUILD to execute with approval (SIMULATED).",
			}
			outcome = OutcomeAsk
		} else {
			lines = []string{
				fmt.Sprintf("Plan for: %s (SIMULATED)\n1. Inspect workspace 2. Draft change 3. Verify", summary),
				"No tools run in PLAN mode. Switch to BUILD to execute with approval (SIMULATED).",
			}
			outcome = OutcomePlan
		}
		for _, l := range lines {
			if isCancelled(cancelled) {
				m.send(Event{Kind: EvRunFailed, SessionID: sessionID, TaskID: taskID, Text: "run cancelled"})
				return
			}
			m.send(Event{Kind: EvAssistantDelta, SessionID: sessionID, TaskID: taskID, Text: l, Simulated: true})
			time.Sleep(40 * time.Millisecond)
		}
		m.send(Event{Kind: EvRunFinished, SessionID: sessionID, TaskID: taskID, Outcome: string(outcome)})
		return
	}

	// Build: propose one fixture tool, gate it, then report.
	m.send(Event{
		Kind: EvAssistantDelta, SessionID: sessionID, TaskID: taskID,
		Text:      fmt.Sprintf("Listing the workspace for %s, then I'll summarise (SIMULATED).", summary),
		Simulated: true,
	})
	time.Sleep(30 * time.Millisecond)

	callID := NewID()
	m.send(Event{Kind: EvToolProposed, SessionID: sessionID, TaskID: taskID, CallID: callID,
		Tool: "list_files", Summary: "list workspace files (fixture)"})
	m.send(Event{Kind: EvApprovalRequired, SessionID: sessionID, TaskID: taskID, CallID: callID,
		Tool: "list_files", Reason: "list workspace files (fixture)"})

	res, ok := m.registry.awaitApproval(m.registry.AskApproval(callID), cancelled, ApprovalTimeout)
	if !ok {
		if isCancelled(cancelled) {
			m.send(Event{Kind: EvToolFinished, SessionID: sessionID, TaskID: taskID, CallID: callID,
				Summary: "run cancelled; tool not executed", Success: false})
			m.send(Event{Kind: EvRunFailed, SessionID: sessionID, TaskID: taskID, Text: "run cancelled"})
		} else {
			m.send(Event{Kind: EvToolFinished, SessionID: sessionID, TaskID: taskID, CallID: callID,
				Summary: "approval timed out; tool not executed", Success: false})
			m.send(Event{Kind: EvRunFinished, SessionID: sessionID, TaskID: taskID, Outcome: string(OutcomeDenied)})
		}
		return
	}
	if res.decision != approved {
		m.send(Event{Kind: EvToolFinished, SessionID: sessionID, TaskID: taskID, CallID: callID, Tool: "list_files",
			Summary: "denied by approver; tool not executed", Success: false})
		m.send(Event{Kind: EvAssistantDelta, SessionID: sessionID, TaskID: taskID,
			Text: "Understood — skipping the tool (SIMULATED).", Simulated: true})
		m.send(Event{Kind: EvRunFinished, SessionID: sessionID, TaskID: taskID, Outcome: string(OutcomeDenied)})
		return
	}

	m.send(Event{Kind: EvToolStarted, SessionID: sessionID, TaskID: taskID, CallID: callID, Tool: "list_files"})
	m.send(Event{Kind: EvToolOutput, SessionID: sessionID, TaskID: taskID, CallID: callID, Tool: "list_files",
		Text: "mech.go, wire.go, tools.go (SIMULATED fixture listing)", Simulated: true})
	m.send(Event{Kind: EvToolFinished, SessionID: sessionID, TaskID: taskID, CallID: callID, Tool: "list_files",
		Summary: "listed 3 files (SIMULATED)", Success: true})
	m.send(Event{Kind: EvAssistantDelta, SessionID: sessionID, TaskID: taskID,
		Text: "Done: fixture run complete. Review the tool result (SIMULATED).", Simulated: true})
	m.send(Event{Kind: EvRunFinished, SessionID: sessionID, TaskID: taskID, Outcome: string(OutcomeComplete)})
}

// summarize trims a prompt down to something quotable in a fixture line.
func summarize(prompt string) string {
	p := strings.TrimSpace(strings.ReplaceAll(prompt, "\n", " "))
	if r := []rune(p); len(r) > 60 {
		p = string(r[:57]) + "..."
	}
	if p == "" {
		p = "your request"
	}
	return p
}
