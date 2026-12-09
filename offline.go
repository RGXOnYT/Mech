package mech

import "errors"

// OfflineRuntime is the placeholder runtime a fresh install runs on. It is not
// a mock: it never invents an answer. It holds the window open, keeps the
// transcript and settings usable, and refuses to start a run until a real
// provider is connected.
//
// This is the difference between "the app has no model yet" and "the app is
// pretending to have one". The former is a setup step; the latter is a lie the
// operator only discovers when they rely on the output.
type OfflineRuntime struct {
	events chan Event
	target LiveTarget
}

// NewOfflineRuntime returns the placeholder runtime.
func NewOfflineRuntime() *OfflineRuntime {
	return &OfflineRuntime{
		events: make(chan Event),
		target: LiveTarget{Preset: Offline, Model: "no model", Effort: EffortMedium},
	}
}

// Subscribe implements Runtime. Offline runs never emit events.
func (o *OfflineRuntime) Subscribe() <-chan Event { return o.events }

// Label implements Runtime.
func (o *OfflineRuntime) Label() string { return "offline" }

// Workspace implements Runtime. Tools belong to a live provider, so there is
// no sandbox to report until one is connected.
func (o *OfflineRuntime) Workspace() string { return "" }

// Close implements Runtime. There are no goroutines to stop.
func (o *OfflineRuntime) Close() {}

// Target returns the placeholder target.
func (o *OfflineRuntime) Target() LiveTarget { return o.target }

// SetTarget refuses: there is no model behind the placeholder.
func (o *OfflineRuntime) SetTarget(_ ProviderID, _ string) error {
	return errors.New("no provider is connected")
}

// SetEffort keeps the nominal effort so the picker still has something to show.
func (o *OfflineRuntime) SetEffort(e Effort) { o.target.Effort = e }

// StartRun refuses and explains what to do. The app turns this into a system
// row, so the operator sees a next step rather than a silent no-op.
func (o *OfflineRuntime) StartRun(_, _ string, _ Mode, _ []Turn, _ ...RunOption) (string, error) {
	return "", errors.New("no provider is connected — open Settings → Providers and add a key")
}

// CancelRun implements Runtime.
func (o *OfflineRuntime) CancelRun(_, _ string) error { return nil }

// Approve implements Runtime. Nothing is ever waiting.
func (o *OfflineRuntime) Approve(_ string) error { return nil }

// Deny implements Runtime. Nothing is ever waiting.
func (o *OfflineRuntime) Deny(_, _ string) error { return nil }

// Answer implements Runtime. Nothing is ever waiting.
func (o *OfflineRuntime) Answer(_, _ string) error { return nil }

// Usage implements Runtime. Offline spends nothing.
func (o *OfflineRuntime) Usage(_ string) int { return 0 }
