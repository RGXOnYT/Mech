package mech

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Media generation through the connected OpenAI provider: image_generate
// (gpt-image-1) and text_to_speech (tts-1). These spend the operator's
// quota, so they only run behind the normal approval gate like every
// other tool, and they snapshot an existing target file first.

// openAIMediaBase is a var so tests can point the media calls at a stub.
var openAIMediaBase = "https://api.openai.com/v1"

func (l *LiveRuntime) openAIKey() (string, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	key := l.keys[OpenAI]
	return key, l.target.Preset == OpenAI && key != ""
}

func (l *LiveRuntime) mediaGate() (string, *ToolOutcome) {
	if l.target.Preset != OpenAI {
		return "", &ToolOutcome{false, "needs the OpenAI provider", "Error: media generation needs the OpenAI provider connected (Settings → Providers). This runs on the OpenAI account's quota."}
	}
	key, ok := l.openAIKey()
	if !ok || key == "" {
		return "", &ToolOutcome{false, "no OpenAI key", "Error: no OpenAI API key saved (Settings → Providers)."}
	}
	return key, nil
}

func (l *LiveRuntime) generateImage(call ToolCall) ToolOutcome {
	key, gate := l.mediaGate()
	if gate != nil {
		return *gate
	}
	prompt := strings.TrimSpace(call.Arg("prompt"))
	if prompt == "" {
		return ToolOutcome{false, "no prompt", "Error: image_generate needs a prompt"}
	}
	path := strings.TrimSpace(call.Arg("path"))
	if path == "" {
		path = "generated-image.png"
	}
	model := strings.TrimSpace(call.Arg("model"))
	if model == "" {
		model = "gpt-image-1"
	}
	size := strings.TrimSpace(call.Arg("size"))
	if size == "" {
		size = "1024x1024"
	}
	body, _ := json.Marshal(map[string]any{
		"model": model, "prompt": prompt, "size": size, "n": 1,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, openAIMediaBase+"/images/generations", bytes.NewReader(body))
	if err != nil {
		return failure(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := l.http.Do(req)
	if err != nil {
		return failure(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return failure(err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return ToolOutcome{false, "image generation failed", fmt.Sprintf("Error: HTTP %s: %s", resp.Status, truncateRunes(string(raw), 500))}
	}
	var parsed struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
			URL     string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Data) == 0 {
		return ToolOutcome{false, "image generation failed", "Error: unexpected response shape from the images endpoint"}
	}
	var data []byte
	if parsed.Data[0].B64JSON != "" {
		data, err = base64.StdEncoding.DecodeString(parsed.Data[0].B64JSON)
		if err != nil {
			return failure(err)
		}
	} else if parsed.Data[0].URL != "" {
		gctx, gcancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer gcancel()
		greq, gerr := http.NewRequestWithContext(gctx, http.MethodGet, parsed.Data[0].URL, nil)
		if gerr != nil {
			return failure(gerr)
		}
		gresp, gerr := l.http.Do(greq)
		if gerr != nil {
			return failure(gerr)
		}
		defer gresp.Body.Close()
		data, err = io.ReadAll(io.LimitReader(gresp.Body, 32<<20))
		if err != nil {
			return failure(err)
		}
	} else {
		return ToolOutcome{false, "image generation failed", "Error: the images endpoint returned no image data"}
	}
	_ = CaptureSnapshot(l.workspace, "image_generate", []string{path})
	full, err := l.workspace.Resolve(path)
	if err != nil {
		return failure(err)
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return failure(err)
	}
	if err := os.WriteFile(full, data, 0o644); err != nil {
		return failure(err)
	}
	return ToolOutcome{true, "generated image " + path, fmt.Sprintf("Generated %s with %s (%d bytes) at %s", prompt, model, len(data), path)}
}

func (l *LiveRuntime) synthesizeSpeech(call ToolCall) ToolOutcome {
	key, gate := l.mediaGate()
	if gate != nil {
		return *gate
	}
	text := strings.TrimSpace(call.Arg("text"))
	if text == "" {
		text = strings.TrimSpace(call.Arg("input"))
	}
	if text == "" {
		return ToolOutcome{false, "no text", "Error: text_to_speech needs the text to speak in text"}
	}
	format := strings.TrimSpace(call.Arg("format"))
	if format == "" {
		format = "mp3"
	}
	path := strings.TrimSpace(call.Arg("path"))
	if path == "" {
		path = "speech." + format
	}
	voice := strings.TrimSpace(call.Arg("voice"))
	if voice == "" {
		voice = "alloy"
	}
	model := strings.TrimSpace(call.Arg("model"))
	if model == "" {
		model = "tts-1"
	}
	body, _ := json.Marshal(map[string]any{
		"model": model, "voice": voice, "input": text, "response_format": format,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, openAIMediaBase+"/audio/speech", bytes.NewReader(body))
	if err != nil {
		return failure(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := l.http.Do(req)
	if err != nil {
		return failure(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return failure(err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return ToolOutcome{false, "speech synthesis failed", fmt.Sprintf("Error: HTTP %s: %s", resp.Status, truncateRunes(string(data), 500))}
	}
	_ = CaptureSnapshot(l.workspace, "text_to_speech", []string{path})
	full, err := l.workspace.Resolve(path)
	if err != nil {
		return failure(err)
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return failure(err)
	}
	if err := os.WriteFile(full, data, 0o644); err != nil {
		return failure(err)
	}
	return ToolOutcome{true, "synthesized speech " + path, fmt.Sprintf("Spoke %d characters with %s voice %s saved to %s (%d bytes)", len([]rune(text)), model, voice, path, len(data))}
}
