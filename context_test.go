package mech

import (
	"strings"
	"testing"
)

// Compaction must keep the operator's original request, the newest tool
// results, and the exact tool-call/result pairing providers require.
func TestCompactContextKeepsGoalAndToolPairs(t *testing.T) {
	preset := OpenAI
	history := []Turn{
		{User: "build the original feature", Assistant: "I will start by exploring."},
		{User: "continue", Assistant: "still working"},
		{User: "keep going", Assistant: "almost done"},
		{User: "finish it", Assistant: "final step"},
		{User: "verify", Assistant: "checking"},
	}
	var followups []any
	var starts []int
	for i := 0; i < 6; i++ {
		id := itoa(i)
		starts = append(starts, len(followups))
		followups = append(followups, toolFollowups(preset, "", []ToolCall{{ID: id, Name: "read_file", Arguments: map[string]any{"path": "main.go"}}})...)
		followups = append(followups, toolResultMessage(preset, ToolCall{ID: id, Name: "read_file"}, "line 1: FAILED: undefined symbol at main.go:12\n"+strings.Repeat("filler ", 200)))
	}
	// A high usage estimate forces compaction.
	res := compactContext(preset, 10000, 8000, history, followups, append(starts, len(followups)))
	if res.droppedTurns == 0 && res.droppedRounds == 0 {
		t.Fatal("nothing compacted")
	}
	if res.history[0].User != "build the original feature" {
		t.Errorf("original goal lost: %+v", res.history[0])
	}
	if len(res.followups) < 2 {
		t.Fatalf("too few followups left: %d", len(res.followups))
	}
	note, ok := res.followups[0].(map[string]any)
	if !ok || note["role"] != "user" {
		t.Fatalf("first followup should be the digest user turn: %+v", res.followups[0])
	}
	text, _ := note["content"].(string)
	if !strings.Contains(text, "FAILED: undefined symbol") || !strings.Contains(text, "read_file") {
		t.Errorf("digest lost high-signal lines: %s", text)
	}
	// Every assistant tool_calls turn that remains must have its tool result.
	pending := map[string]bool{}
	for _, m := range res.followups {
		obj, ok := m.(map[string]any)
		if !ok {
			continue
		}
		if calls, ok := obj["tool_calls"].([]any); ok {
			for _, c := range calls {
				cm, _ := c.(map[string]any)
				id, _ := cm["id"].(string)
				pending[id] = true
			}
		}
		if id, ok := obj["tool_call_id"].(string); ok {
			delete(pending, id)
		}
	}
	if len(pending) != 0 {
		t.Fatalf("dangling tool_calls after compaction: %v", pending)
	}
	if len(res.roundStarts) != len(starts)-res.droppedRounds {
		t.Errorf("roundStarts = %d, want %d", len(res.roundStarts), len(starts)-res.droppedRounds)
	}
	for i, s := range res.roundStarts {
		if s < 1 || s >= len(res.followups) {
			t.Errorf("roundStarts[%d] = %d out of range (len %d)", i, s, len(res.followups))
		}
	}
}

func TestCompactContextAllProtocols(t *testing.T) {
	for _, preset := range []ProviderID{OpenAI, Anthropic, Gemini} {
		followups := []any{
			toolFollowups(preset, "", []ToolCall{{ID: "1", Name: "read_file", Arguments: map[string]any{"path": "a.go"}}}),
			toolResultMessage(preset, ToolCall{ID: "1", Name: "read_file"}, "first result"),
			toolFollowups(preset, "", []ToolCall{{ID: "2", Name: "edit_file", Arguments: map[string]any{"path": "a.go"}}}),
			toolResultMessage(preset, ToolCall{ID: "2", Name: "edit_file"}, "edited a.go"),
		}
		res := compactContext(preset, 8000, 7000, nil, followups, []int{0, 2, 4})
		if res.droppedRounds != 1 {
			t.Fatalf("%s: dropped %d rounds, want 1", preset, res.droppedRounds)
		}
		if len(res.followups) < 3 {
			t.Fatalf("%s: followups = %d, want digest + last round", preset, len(res.followups))
		}
		note := res.followups[0].(map[string]any)
		wantRole := "user"
		if preset.Protocol() == ProtoGemini {
			// Gemini uses "user" too; just verify a text part exists.
			parts, _ := note["parts"].([]any)
			if len(parts) == 0 {
				t.Fatalf("gemini digest has no parts: %+v", note)
			}
			continue
		}
		if note["role"] != wantRole {
			t.Errorf("%s: digest role = %v", preset, note["role"])
		}
	}
}
