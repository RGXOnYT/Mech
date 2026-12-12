package mech

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func mediaTestRuntime(t *testing.T, ws *Workspace) *LiveRuntime {
	t.Helper()
	var sawAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/images/generations":
			if !strings.Contains(string(body), "a cat") {
				t.Errorf("image request missing prompt: %s", body)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString([]byte("PNGDATA")) + `"}]}`))
		case "/audio/speech":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("MP3DATA"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	old := openAIMediaBase
	openAIMediaBase = srv.URL
	t.Cleanup(func() { openAIMediaBase = old })

	rt, err := NewLiveRuntime(map[ProviderID]string{OpenAI: "sk-test"}, OpenAI, "gpt-5", EffortLow, ws)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sawAuth })
	return rt
}

func TestImageGenerateAndSpeech(t *testing.T) {
	ws, err := NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt := mediaTestRuntime(t, ws)

	out := rt.generateImage(ToolCall{Name: "image_generate", Arguments: map[string]any{"prompt": "a cat", "path": "cat.png"}})
	if !out.Success {
		t.Fatalf("generateImage = %+v", out)
	}
	got, err := ws.ReadRaw("cat.png")
	if err != nil || got != "PNGDATA" {
		t.Fatalf("cat.png = %q, err=%v", got, err)
	}

	out = rt.synthesizeSpeech(ToolCall{Name: "text_to_speech", Arguments: map[string]any{"text": "hello", "path": "s.mp3"}})
	if !out.Success {
		t.Fatalf("synthesizeSpeech = %+v", out)
	}
	if body, err := ws.ReadRaw("s.mp3"); err != nil || body != "MP3DATA" {
		t.Fatalf("s.mp3 = %q, err=%v", body, err)
	}

	// The gate: media tools refuse on a non-OpenAI provider.
	rt.target.Preset = Anthropic
	if out := rt.generateImage(ToolCall{Name: "image_generate", Arguments: map[string]any{"prompt": "x"}}); out.Success || !strings.Contains(out.Detail, "OpenAI") {
		t.Fatalf("anthropic gate = %+v, want refusal naming OpenAI", out)
	}
}
