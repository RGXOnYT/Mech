package mech

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// Host owns the runtime and the network, keeping them out of App so the app
// layer stays pure and testable.
//
// The window drives the same Host: it posts an action and the host runs it.
// effects into Host.Run, and the desktop GUI posts them over HTTP. The
// runtime-swap dance lives here once, because getting it wrong means events
// go to a dead channel and runs hang on "running" forever.
type Host struct {
	app     *App
	runtime Runtime
	ws      *Workspace
	// fetching dedupes in-flight model fetches per provider: the picker,
	// /model and the launch prefetch can all ask for the same catalog at
	// once, and the second request would only re-fetch what the first is
	// already bringing back.
	fetchMu  sync.Mutex
	fetching map[ProviderID]bool
	// seenGen tracks which runtime we are subscribed to. Each runtime owns its
	// own event channel, so swapping one without re-subscribing silently drops
	// every later event and runs hang on "running" forever.
	seenGen int
	mu      sync.Mutex
	// guard serialises every call into the app. The window's loop owns
	// the app, but the desktop GUI serves requests from many goroutines while
	// the runtime pump writes from another, so both go through here.
	guard sync.Mutex
}

// NewHost wires a host to an app and its runtime.
func NewHost(app *App, rt Runtime) *Host {
	return &Host{app: app, runtime: rt, seenGen: app.RuntimeGen()}
}

// Do runs fn with the app locked. Front ends that touch the app from more
// than one goroutine use it so the app is only ever written by one of them
// at a time.
func (h *Host) Do(fn func()) {
	h.guard.Lock()
	defer h.guard.Unlock()
	fn()
}

// Current returns the live runtime and the generation it belongs to.
func (h *Host) Current() (Runtime, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.runtime, h.seenGen
}

// SyncFromApp adopts a runtime the app swapped in, closing the old one.
func (h *Host) SyncFromApp() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.app.RuntimeGen() == h.seenGen {
		return
	}
	old := h.runtime
	h.runtime = h.app.Runtime()
	h.seenGen = h.app.RuntimeGen()
	if h.runtime != nil && old != nil && h.runtime != old {
		old.Close()
	}
}

// Pump folds runtime events into the app, re-subscribing whenever the app
// swaps runtimes (each runtime owns its channel).
func (h *Host) Pump(done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		default:
		}
		// Read the swap channel before syncing: if a swap lands between these
		// steps, the channel we hold is already closed and the select below
		// wakes immediately instead of missing the new runtime.
		swap := h.swapChan()
		h.SyncFromApp()
		rt, gen := h.Current()
		if rt == nil {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		events := rt.Subscribe()
		// Drain this runtime until a swap or shutdown.
		swapped := false
		for !swapped {
			select {
			case <-done:
				return
			case <-swap:
				swapped = true
			case ev, ok := <-events:
				if !ok {
					// A closed channel means this runtime is gone. If the app
					// swapped in a new one, resubscribe; otherwise stop.
					if h.runtimeGen() == gen {
						return
					}
					swapped = true
					break
				}
				// If the app swapped underneath us, drop stale events and
				// resubscribe to the new runtime.
				if h.runtimeGen() != gen {
					swapped = true
					break
				}
				h.handleEvent(ev)
			}
		}
	}
}

// swapChan reads the app's runtime-swap signal under the guard.
func (h *Host) swapChan() <-chan struct{} {
	var ch <-chan struct{}
	h.Do(func() { ch = h.app.RuntimeSwap() })
	return ch
}

// handleEvent folds one event and runs its commands. A panic in one event must
// not take the window down with it: the pump is the only reader of the runtime
// channel, and a dead pump looks exactly like a frozen app.
func (h *Host) handleEvent(ev Event) {
	defer func() {
		if r := recover(); r != nil {
			h.say(fmt.Sprintf("internal error while handling a run event: %v", r))
		}
	}()
	for _, c := range h.applyEvent(ev) {
		h.Run(c)
	}
}

// runtimeGen reads the app's runtime generation under the guard.
func (h *Host) runtimeGen() int {
	var gen int
	h.Do(func() { gen = h.app.RuntimeGen() })
	return gen
}

// applyEvent folds one runtime event into the app and returns its commands.
func (h *Host) applyEvent(ev Event) []Command {
	var cmds []Command
	h.Do(func() { cmds = h.app.ApplyEvent(ev) })
	return cmds
}

// say pushes a system line into the app under the guard.
func (h *Host) say(text string) {
	h.Do(func() { h.app.PushSystem(text) })
}

// Run executes one queued command.
func (h *Host) Run(c Command) {
	switch c.Kind {
	case EffectNone:
		return

	case EffectStartRun:
		// Use the current runtime: it may have been swapped since boot.
		h.SyncFromApp()
		rt, _ := h.Current()
		if rt == nil {
			h.say("Could not start run: no runtime")
			return
		}
		if _, err := rt.StartRun(c.Session, c.Prompt, c.Mode, c.History, RunOption{Images: c.Images}); err != nil {
			h.say("Could not start run: " + err.Error())
		}

	case EffectCancelRun:
		rt, _ := h.Current()
		if rt == nil {
			return
		}
		if err := rt.CancelRun(c.Session, c.TaskID); err != nil {
			h.say("Could not stop run: " + err.Error())
		}

	case EffectApprove:
		rt, _ := h.Current()
		if rt == nil {
			return
		}
		if err := rt.Approve(c.CallID); err != nil {
			h.say("Approve failed: " + err.Error())
		}

	case EffectDeny:
		rt, _ := h.Current()
		if rt == nil {
			return
		}
		if err := rt.Deny(c.CallID, c.Reason); err != nil {
			h.say("Deny failed: " + err.Error())
		}

	case EffectAnswer:
		rt, _ := h.Current()
		if rt == nil {
			return
		}
		if err := rt.Answer(c.CallID, c.Reason); err != nil {
			h.say("Answer failed: " + err.Error())
		}

	case EffectFetchModels:
		// Async: a fetch can take seconds (15s timeout). Running it inline
		// held the whole act() response — picker click included — hostage
		// to the network. The result lands via SetModelInfo* and the next
		// snapshot poll picks it up.
		go h.FetchModels(c)

	case EffectShutdown:
		// Swapping the runtime cancels the old one so its goroutines stop.
		h.SyncFromApp()
	}
}

// FetchModels GETs the provider's live model list and hands it to the app,
// including the context windows the provider reported. A quiet command (the
// launch prefetch) only stores the list; it must not open the picker or
// steal focus when it lands.
func (h *Host) FetchModels(c Command) {
	p := c.Provider
	h.fetchMu.Lock()
	if h.fetching == nil {
		h.fetching = map[ProviderID]bool{}
	}
	if h.fetching[p] {
		h.fetchMu.Unlock()
		return // already in flight; its result lands for everyone
	}
	h.fetching[p] = true
	h.fetchMu.Unlock()
	defer func() {
		h.fetchMu.Lock()
		delete(h.fetching, p)
		h.fetchMu.Unlock()
	}()
	key := LoadAllKeys()[p]
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	client := &http.Client{Timeout: 15 * time.Second}
	models, err := FetchModelInfo(ctx, client, p, key, baseURLFor(p))
	if c.Quiet {
		h.Do(func() { h.app.SetModelInfoQuiet(p, models, err) })
		return
	}
	h.Do(func() { h.app.SetModelInfo(p, models, err) })
}
