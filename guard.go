package mech

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Progress guard for long runs. Raising the tool-round budget lets the model
// do real multi-file work, but a model that gets stuck repeating one failing
// call must not burn 32 rounds of quota. This tracks identical calls and
// consecutive failures, injects one clear recovery message, and finally stops
// the run if nothing changes.

const (
	maxRepeatedCall = 3
	maxFailuresWarn = 5
	maxFailuresStop = 9
	maxRepeatedRound = 3
)

type progressGuard struct {
	calls        map[string]int
	failures     int
	warnedFail   bool
	lastRound    string
	roundRepeats int
	warnedRound  bool
}

func newProgressGuard() *progressGuard {
	return &progressGuard{calls: map[string]int{}}
}

func callSignature(call ToolCall) string {
	b, err := json.Marshal(call.Arguments)
	if err != nil {
		return call.Name + "|"
	}
	return call.Name + "|" + string(b)
}

// before reports a repeated identical call. The caller skips execution and
// returns the warning as tool output so the model can change approach.
func (g *progressGuard) before(call ToolCall) (string, bool) {
	sig := callSignature(call)
	g.calls[sig]++
	if g.calls[sig] < maxRepeatedCall {
		return "", false
	}
	return fmt.Sprintf("Progress guard: this exact %s call has been repeated %d times with no change. "+
		"Stop repeating it: re-read the file, check the error, or change approach. If you are blocked, tell the operator.",
		call.Name, g.calls[sig]), true
}

// after tracks consecutive failures and returns a recovery warning at the
// threshold, then a hard stop when the run is clearly spinning.
func (g *progressGuard) after(success bool) (string, bool) {
	if success {
		g.failures = 0
		g.warnedFail = false
		return "", false
	}
	g.failures++
	if g.failures >= maxFailuresStop {
		return fmt.Sprintf("Progress guard: %d consecutive failed tool calls — stopping the run instead of burning quota.", g.failures), true
	}
	if g.failures >= maxFailuresWarn && !g.warnedFail {
		g.warnedFail = true
		return fmt.Sprintf("Progress guard: %d consecutive failed tool calls. Re-examine the workspace and change approach; "+
			"do not keep retrying the same kind of call.", g.failures), false
	}
	return "", false
}

// round detects an A → B → A → B oscillation across whole tool rounds.
func (g *progressGuard) round(calls []ToolCall) string {
	if len(calls) == 0 {
		return ""
	}
	var sigs []string
	for _, c := range calls {
		sigs = append(sigs, callSignature(c))
	}
	sig := strings.Join(sigs, "\n")
	if sig == g.lastRound {
		g.roundRepeats++
	} else {
		g.lastRound = sig
		g.roundRepeats = 1
	}
	if g.roundRepeats >= maxRepeatedRound && !g.warnedRound {
		g.warnedRound = true
		return "Progress guard: the last several tool rounds were identical. Stop looping and either make a different change or report what is blocking you."
	}
	return ""
}
