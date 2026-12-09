package mech

import (
	"strings"
	"testing"
)

// Each protocol has its own shape for an image, but all three must carry the
// picture and the prompt exactly once.
func TestBuildJobCarriesImagesForEveryProtocol(t *testing.T) {
	images := []ChatImage{
		{MIME: "image/jpeg", Data: "AAAA"},
		{MIME: "image/png", Data: "BBBB"},
	}

	t.Run("openai", func(t *testing.T) {
		body := obj(t, BuildJobWithImages(OpenAI, "https://x/v1", "m", EffortMedium,
			ModeAsk, "look", nil, nil, images).Body, "body")
		msgs := arr(t, body["messages"], "messages")
		if len(msgs) != 2 {
			t.Fatalf("messages = %d, want system + one user turn", len(msgs))
		}
		parts := arr(t, obj(t, msgs[1], "user")["content"], "parts")
		if len(parts) != 3 {
			t.Fatalf("parts = %d, want text + two images", len(parts))
		}
		if got := str(t, obj(t, parts[0], "text")["text"], "text"); got != "look" {
			t.Errorf("text part = %q", got)
		}
		first := obj(t, obj(t, parts[1], "image")["image_url"], "image_url")
		if got := str(t, first["url"], "url"); got != "data:image/jpeg;base64,AAAA" {
			t.Errorf("first image = %q", got)
		}
	})

	t.Run("anthropic", func(t *testing.T) {
		body := obj(t, BuildJobWithImages(Anthropic, "https://x", "m", EffortMedium,
			ModeAsk, "look", nil, nil, images).Body, "body")
		msgs := arr(t, body["messages"], "messages")
		if len(msgs) != 1 {
			t.Fatalf("messages = %d, want one user turn", len(msgs))
		}
		blocks := arr(t, obj(t, msgs[0], "user")["content"], "content")
		if len(blocks) != 3 {
			t.Fatalf("blocks = %d, want two images + text", len(blocks))
		}
		source := obj(t, obj(t, blocks[0], "image")["source"], "source")
		if got := str(t, source["media_type"], "media_type"); got != "image/jpeg" {
			t.Errorf("media_type = %q", got)
		}
		if got := str(t, obj(t, blocks[2], "text")["text"], "text"); got != "look" {
			t.Errorf("text block = %q", got)
		}
	})

	t.Run("gemini", func(t *testing.T) {
		body := obj(t, BuildJobWithImages(Gemini, "https://x", "m", EffortMedium,
			ModeAsk, "look", nil, nil, images).Body, "body")
		contents := arr(t, body["contents"], "contents")
		if len(contents) != 1 {
			t.Fatalf("contents = %d, want one user turn", len(contents))
		}
		parts := arr(t, obj(t, contents[0], "user")["parts"], "parts")
		if len(parts) != 3 {
			t.Fatalf("parts = %d, want two images + text", len(parts))
		}
		mime := str(t, obj(t, obj(t, parts[0], "image")["inline_data"], "inline_data")["mime_type"], "mime_type")
		if mime != "image/jpeg" {
			t.Errorf("mime_type = %q", mime)
		}
		if got := str(t, obj(t, parts[2], "text")["text"], "text"); got != "look" {
			t.Errorf("text part = %q", got)
		}
	})
}

// The image and the prompt share one user turn. A replay that also appends the
// prompt as plain text would send it twice.
func TestBuildJobDoesNotRepeatThePromptBesideAnImage(t *testing.T) {
	job := BuildJobWithImages(OpenAI, "https://x/v1", "m", EffortMedium, ModeAsk,
		"unique-prompt-text", nil, nil, []ChatImage{{MIME: "image/png", Data: "AAAA"}})
	body := obj(t, job.Body, "body")
	msgs := arr(t, body["messages"], "messages")
	count := 0
	for _, raw := range msgs {
		msg := obj(t, raw, "message")
		if text, ok := msg["content"].(string); ok && strings.Contains(text, "unique-prompt-text") {
			count++
		}
		if parts, ok := msg["content"].([]any); ok {
			for _, part := range parts {
				if text, ok := obj(t, part, "part")["text"].(string); ok && strings.Contains(text, "unique-prompt-text") {
					count++
				}
			}
		}
	}
	if count != 1 {
		t.Errorf("prompt appears %d times, want once", count)
	}
}

// A follow-up question must still see the picture and the text file that were
// sent one turn earlier: history rebuilds them from the stored transcript.
func TestHistoryReplaysAttachments(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	a := NewApp(NewMockRuntime(), nil, "proj")
	if _, err := a.Attach("shot.png", "image/png", []byte("\x89PNG\r\n\x1a\noperator-picture")); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Attach("notes.txt", "text/plain", []byte("remember this file")); err != nil {
		t.Fatal(err)
	}
	a.SetDraft("describe it")
	if cmds := a.Submit(); len(cmds) != 1 {
		t.Fatalf("submit = %+v", cmds)
	}

	history := a.Manager().History(a.Manager().Active)
	if len(history) != 1 {
		t.Fatalf("history = %+v", history)
	}
	if len(history[0].Images) != 1 || history[0].Images[0].MIME != "image/png" {
		t.Fatalf("history images = %+v", history[0].Images)
	}
	if !strings.Contains(history[0].User, "remember this file") {
		t.Errorf("history lost the text attachment: %q", history[0].User)
	}

	job := BuildJobWithImages(Anthropic, "https://x", "m", EffortMedium, ModeAsk,
		"and now?", history, nil, nil)
	body := obj(t, job.Body, "body")
	msgs := arr(t, body["messages"], "messages")
	if len(msgs) != 2 {
		t.Fatalf("messages = %d, want the earlier turn and the follow-up", len(msgs))
	}
	blocks := arr(t, obj(t, msgs[0], "earlier")["content"], "content")
	sawImage, sawText := false, false
	for _, raw := range blocks {
		block := obj(t, raw, "block")
		switch block["type"] {
		case "image":
			sawImage = true
		case "text":
			sawText = strings.Contains(str(t, block["text"], "text"), "remember this file")
		}
	}
	if !sawImage || !sawText {
		t.Errorf("earlier turn lost attachment context: image=%v text=%v", sawImage, sawText)
	}
}
