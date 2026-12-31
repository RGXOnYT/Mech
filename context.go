package mech

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Context compaction for long runs on real projects.
//
// The naive version of compression — drop the oldest N turns and keep the last
// few messages — breaks tool-calling protocols: OpenAI and Anthropic reject a
// request when an assistant tool-use turn is missing its matching tool result,
// and dropping old turns loses the operator's actual goal. Compaction here
// works on whole tool rounds, preserves the original request, and writes a
// compact digest of what was dropped back into the conversation as a plain
// user turn (legal in every protocol).

const (
	compactionTargetPct = 55 // aim for well under the window after compacting
	compactionMinKeepTurns = 4
	compactionMaxDigest    = 2600
	compactionRoundDigest  = 520
)

type compactionResult struct {
	history       []Turn
	followups     []any
	roundStarts   []int // rebased offsets into followups
	droppedTurns  int
	droppedRounds int
	digest        string
}

// compactContext trims history and tool rounds until the estimated request fits
// comfortably inside limit. bounds holds the start offset of every tool round
// followed by the current length of followups; dropping round i removes
// followups[bounds[i]:bounds[i+1]] as a unit.
func compactContext(preset ProviderID, limit, used int, history []Turn, followups []any, bounds []int) compactionResult {
	res := compactionResult{history: history, followups: followups}
	if len(bounds) < 2 || limit <= 0 {
		return res
	}
	target := limit * compactionTargetPct / 100
	if target <= 0 {
		return res
	}

	// Keep the first user turn: it states what the operator asked for. Drop
	// from the middle of history, never the newest turns.
	keepHistory := compactionMinKeepTurns
	if keepHistory > len(history) {
		keepHistory = len(history)
	}
	var turnDigest strings.Builder
	if len(history) > keepHistory+1 {
		dropped := history[1 : len(history)-keepHistory]
		res.droppedTurns = len(dropped)
		turnDigest.WriteString("Earlier conversation (" + fmtInt(len(dropped)) + " turns):\n")
		for _, t := range dropped {
			if u := strings.TrimSpace(t.User); u != "" {
				turnDigest.WriteString("- user: " + truncateRunes(singleLine(u), 140) + "\n")
			}
			if a := strings.TrimSpace(t.Assistant); a != "" {
				turnDigest.WriteString("  assistant: " + truncateRunes(singleLine(a), 140) + "\n")
			}
		}
		kept := make([]Turn, 0, keepHistory+1)
		kept = append(kept, history[0])
		kept = append(kept, history[len(history)-keepHistory:]...)
		res.history = kept
	}

	// Drop whole old tool rounds from the front until the size estimate is
	// under target, always leaving the newest round intact so the final tool
	// results are never lost.
	var roundDigest strings.Builder
	roundDigest.WriteString(turnDigest.String())
	drop := 0
	maxDrop := len(bounds) - 2 // bounds[last] is the sentinel; keep >= 1 round
	for drop < maxDrop && estimateTokens(res.followups, res.history, used) > target {
		start, end := bounds[drop], bounds[drop+1]
		d := followupDigest(res.followups[start:end])
		if d != "" {
			roundDigest.WriteString("- earlier tool round: " + d + "\n")
		}
		drop++
	}
	res.droppedRounds = drop

	if drop == 0 && res.droppedTurns == 0 {
		return compactionResult{history: history, followups: followups}
	}
	digest := truncateRunes(strings.TrimRight(roundDigest.String(), "\n"), compactionMaxDigest)
	note := compactionMessage(preset, digest, res.droppedTurns, res.droppedRounds, estimateTokens(followups, history, used), limit)
	tail := followups
	starts := bounds
	if drop > 0 {
		tail = append([]any(nil), followups[bounds[drop]:]...)
		starts = bounds[drop:]
	}
	res.followups = append([]any{note}, tail...)
	res.roundStarts = make([]int, 0, len(starts)-1)
	for _, s := range starts[:len(starts)-1] {
		res.roundStarts = append(res.roundStarts, s-bounds[drop]+1)
	}
	res.digest = digest
	return res
}

// estimateTokens uses the last reported request size as the base and adjusts
// for what compaction has actually removed, so repeated compaction calls do
// not keep trimming the same already-small conversation.
func estimateTokens(followups []any, history []Turn, base int) int {
	bytes := 0
	for _, f := range followups {
		if b, err := json.Marshal(f); err == nil {
			bytes += len(b)
		}
	}
	for _, t := range history {
		bytes += len(t.User) + len(t.Assistant)
		for _, img := range t.Images {
			bytes += len(img.Data)
		}
	}
	est := bytes / 4
	if base > est {
		// base includes the system prompt, tool schemas and operator prompt,
		// which compaction cannot remove.
		return base
	}
	return est
}

// followupDigest pulls the high-signal part of one tool round: the tools used
// and the errors, paths and check results that mattered. Full file contents
// are deliberately left behind.
func followupDigest(msgs []any) string {
	var tools []string
	var signals []string
	for _, m := range msgs {
		obj, ok := m.(map[string]any)
		if !ok {
			continue
		}
		switch obj["role"] {
		case "assistant", "model":
			if calls, ok := obj["tool_calls"].([]any); ok {
				for _, c := range calls {
					tools = append(tools, toolCallNameFromMap(c))
				}
			}
			if blocks, ok := obj["content"].([]any); ok {
				for _, b := range blocks {
					if bm, ok := b.(map[string]any); ok && bm["type"] == "tool_use" {
						if n, ok := bm["name"].(string); ok {
							tools = append(tools, n)
						}
					}
				}
			}
			if parts, ok := obj["parts"].([]any); ok {
				for _, p := range parts {
					if pm, ok := p.(map[string]any); ok {
						if fc, ok := pm["functionCall"].(map[string]any); ok {
							if n, ok := fc["name"].(string); ok {
								tools = append(tools, n)
							}
						}
					}
				}
			}
		case "tool":
			signals = append(signals, digestLines(asString(obj["content"]))...)
		case "user":
			if blocks, ok := obj["content"].([]any); ok {
				for _, b := range blocks {
					if bm, ok := b.(map[string]any); ok && bm["type"] == "tool_result" {
						signals = append(signals, digestLines(asString(bm["content"]))...)
					}
				}
			}
			if parts, ok := obj["parts"].([]any); ok {
				for _, p := range parts {
					if pm, ok := p.(map[string]any); ok {
						if fr, ok := pm["functionResponse"].(map[string]any); ok {
							if resp, ok := fr["response"].(map[string]any); ok {
								signals = append(signals, digestLines(asString(resp["result"]))...)
							}
						}
					}
				}
			}
		}
	}
	var b strings.Builder
	if len(tools) > 0 {
		b.WriteString(strings.Join(tools, ", "))
	}
	if len(signals) > 0 {
		if b.Len() > 0 {
			b.WriteString(" → ")
		}
		b.WriteString(strings.Join(signals, " | "))
	}
	return truncateRunes(b.String(), compactionRoundDigest)
}

func toolCallNameFromMap(c any) string {
	m, ok := c.(map[string]any)
	if !ok {
		return ""
	}
	if f, ok := m["function"].(map[string]any); ok {
		if n, ok := f["name"].(string); ok {
			return n
		}
	}
	return asString(m["name"])
}

func digestLines(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		l := strings.TrimSpace(line)
		if l == "" {
			continue
		}
		low := strings.ToLower(l)
		if strings.Contains(low, "fail") || strings.Contains(low, "error") ||
			strings.Contains(low, "exception") || strings.Contains(low, "traceback") ||
			strings.Contains(low, "cannot") || strings.Contains(low, "not found") ||
			strings.Contains(low, "denied") || strings.Contains(low, "ok") ||
			strings.Contains(low, "passed") || strings.Contains(low, "wrote") ||
			strings.Contains(low, "edited") || strings.Contains(low, "check(s) ran") {
			out = append(out, truncateRunes(singleLine(l), 120))
			if len(out) == 2 {
				break
			}
		}
	}
	return out
}

func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func asString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case map[string]any:
		if b, err := json.Marshal(t); err == nil {
			return string(b)
		}
	case []any:
		var parts []string
		for _, p := range t {
			if s := asString(p); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func compactionMessage(preset ProviderID, digest string, turns, rounds, used, limit int) any {
	text := "Context compaction: " + fmtInt(turns) + " older turn(s) and " + fmtInt(rounds) +
		" earlier tool round(s) were summarized to fit the " + fmtInt(limit) +
		"-token window (was ~" + fmtInt(used) + " tokens). " +
		"The original task and the latest tool results are still present. " +
		"Continue from the digest below; re-read any file whose exact contents you need.\n\n" + digest
	return noticeMessage(preset, text)
}

// noticeMessage builds a plain user turn in the shape the provider expects.
func noticeMessage(preset ProviderID, text string) any {
	switch preset.Protocol() {
	case ProtoAnthropic:
		return map[string]any{
			"role":    "user",
			"content": []any{map[string]any{"type": "text", "text": text}},
		}
	case ProtoGemini:
		return map[string]any{
			"role":  "user",
			"parts": []any{map[string]any{"text": text}},
		}
	default:
		return map[string]any{"role": "user", "content": text}
	}
}

func fmtInt(n int) string {
	return fmt.Sprintf("%d", n)
}
