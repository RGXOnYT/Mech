package mech

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestParseModelList(t *testing.T) {
	tests := []struct {
		name   string
		preset ProviderID
		body   string
		want   []string
	}{
		{"openai", OpenAI, `{"data":[{"id":"gpt-4o"},{"id":"gpt-4o-mini"}]}`, []string{"gpt-4o", "gpt-4o-mini"}},
		{"openrouter", OpenRouter, `{"data":[{"id":"anthropic/claude-3.5-sonnet"}]}`, []string{"anthropic/claude-3.5-sonnet"}},
		{"anthropic", Anthropic, `{"data":[{"id":"claude-sonnet-4-5"},{"id":"claude-opus-4-1"}]}`, []string{"claude-opus-4-1", "claude-sonnet-4-5"}},
		{"ollama uses name not id", Ollama, `{"models":[{"name":"llama3.2:latest"},{"name":"qwen2.5-coder"}]}`, []string{"llama3.2:latest", "qwen2.5-coder"}},
		{"ollama tolerates id too", Ollama, `{"models":[{"id":"mistral"},{"name":"llama3"}]}`, []string{"llama3", "mistral"}},
		{"gemini strips models/ prefix", Gemini, `{"models":[{"name":"models/gemini-2.0-flash"},{"name":"models/gemini-2.5-pro"}]}`, []string{"gemini-2.0-flash", "gemini-2.5-pro"}},
		{"gemini prefix stripped exactly once", Gemini, `{"models":[{"name":"models/models/weird"}]}`, []string{"models/weird"}},
		{"gemini already bare", Gemini, `{"models":[{"name":"gemini-2.0-flash"}]}`, []string{"gemini-2.0-flash"}},
		{"openai keeps models/ prefix", OpenAI, `{"data":[{"id":"models/x"}]}`, []string{"models/x"}},
		{"sorted", OpenAI, `{"data":[{"id":"zeta"},{"id":"alpha"},{"id":"mid"}]}`, []string{"alpha", "mid", "zeta"}},
		{"deduped across fields", Ollama, `{"models":[{"name":"a"},{"id":"a"},{"name":"b"}]}`, []string{"a", "b"}},
		{"empty rows skipped", OpenAI, `{"data":[{"id":""},{},{"id":"x"}]}`, []string{"x"}},
		{"whitespace id kept verbatim", OpenAI, `{"data":[{"id":" x "}]}`, []string{" x "}},

		// garbage must never panic and must never yield junk
		{"garbage", OpenAI, `not json`, []string{}},
		{"empty body", OpenAI, ``, []string{}},
		{"wrong type for data", OpenAI, `{"data":"nope"}`, []string{}},
		{"array at top level", OpenAI, `[{"id":"a"}]`, []string{}},
		{"null", OpenAI, `null`, []string{}},
		{"no models key", OpenAI, `{"object":"list"}`, []string{}},
		{"empty data", OpenAI, `{"data":[]}`, []string{}},
		{"gemini garbage", Gemini, `<html>502 Bad Gateway</html>`, []string{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parseModelList(tc.preset, []byte(tc.body))
			if len(got) != len(tc.want) {
				t.Fatalf("got %q want %q", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("got %q want %q", got, tc.want)
				}
			}
		})
	}
}

// The provider's reported window is the truth; the id table is only a guess.
func TestParseModelInfoCarriesReportedContext(t *testing.T) {
	infos := parseModelInfo(OpenRouter, []byte(`{"data":[
		{"id":"baidu/ernie-5.5-flash-preview:free","context_length":1024000},
		{"id":"openai/gpt-4o"}
	]}`))
	if len(infos) != 2 {
		t.Fatalf("models = %d, want 2", len(infos))
	}
	want := map[string]int{
		"baidu/ernie-5.5-flash-preview:free": 1024000,
		"openai/gpt-4o":                      0,
	}
	for _, m := range infos {
		if got := want[m.ID]; got != m.Context {
			t.Errorf("%s context = %d, want %d", m.ID, m.Context, got)
		}
	}

	gem := parseModelInfo(Gemini, []byte(`{"models":[
		{"name":"models/gemini-2.5-pro","inputTokenLimit":1048576}
	]}`))
	if len(gem) != 1 || gem[0].ID != "gemini-2.5-pro" || gem[0].Context != 1048576 {
		t.Fatalf("gemini models = %+v, want gemini-2.5-pro with a 1,048,576 window", gem)
	}
}

// TestFetchModels_Auth checks each protocol sends the credentials it expects,
// and that a keyless call sends no Authorization header at all.
func TestFetchModels_Auth(t *testing.T) {
	const key = "sk-test-secret-value"
	tests := []struct {
		preset       ProviderID
		key          string
		wantAuth     string // Authorization header, "" means absent
		wantAPIKey   string // x-api-key header
		wantQueryKey string // ?key=
	}{
		{preset: OpenAI, key: key, wantAuth: "Bearer " + key},
		{preset: OpenRouter, key: key, wantAuth: "Bearer " + key},
		{preset: Ollama, key: key, wantAuth: "Bearer " + key},
		{preset: Ollama, key: "", wantAuth: ""},
		{preset: Anthropic, key: key, wantAPIKey: key, wantAuth: ""},
		{preset: Gemini, key: key, wantQueryKey: key, wantAuth: ""},
		{preset: Gemini, key: "", wantQueryKey: "", wantAuth: ""},
	}
	for _, tc := range tests {
		t.Run(string(tc.preset)+"/"+tc.key, func(t *testing.T) {
			var gotPath, gotQueryKey string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				gotQueryKey = r.URL.Query().Get("key")
				if v := r.Header.Get("Authorization"); v != tc.wantAuth {
					t.Errorf("Authorization = %q, want %q", v, tc.wantAuth)
				}
				if v := r.Header.Get("x-api-key"); v != tc.wantAPIKey {
					t.Errorf("x-api-key = %q, want %q", v, tc.wantAPIKey)
				}
				if tc.preset == Anthropic && r.Header.Get("anthropic-version") != anthropicVersion {
					t.Errorf("anthropic-version = %q", r.Header.Get("anthropic-version"))
				}
				_, _ = w.Write([]byte(`{"data":[{"id":"m1"}]}`))
			}))
			defer srv.Close()

			got, err := FetchModels(context.Background(), srv.Client(), tc.preset, tc.key, srv.URL+"/v1")
			if err != nil {
				t.Fatalf("FetchModels: %v", err)
			}
			if gotPath != "/v1/models" {
				t.Errorf("path = %q, want /v1/models", gotPath)
			}
			if gotQueryKey != tc.wantQueryKey {
				t.Errorf("query key = %q, want %q", gotQueryKey, tc.wantQueryKey)
			}
			if len(got) != 1 || got[0] != "m1" {
				t.Errorf("models = %q, want [m1]", got)
			}
		})
	}
}

// TestFetchModels_ErrorHidesSecret is the security check: no error path may
// echo the key back, and a rejection must still name the status code.
func TestFetchModels_ErrorHidesSecret(t *testing.T) {
	const key = "sk-super-secret-do-not-log"

	for _, status := range []int{401, 403, 404, 429, 500, 503} {
		for _, preset := range AllProviders {
			preset := preset
			t.Run(string(preset)+"/"+strconv.Itoa(status), func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(status)
					_, _ = w.Write([]byte(`{"error":{"message":"invalid api key"}}`))
				}))
				defer srv.Close()

				got, err := FetchModels(context.Background(), srv.Client(), preset, key, srv.URL)
				if err == nil {
					t.Fatalf("status %d: expected error, got models %q", status, got)
				}
				msg := err.Error()
				if strings.Contains(msg, key) {
					t.Fatalf("error leaks the API key: %q", msg)
				}
				if strings.Contains(msg, srv.URL) {
					t.Fatalf("error leaks the request URL: %q", msg)
				}
				if !strings.Contains(msg, strconv.Itoa(status)) {
					t.Errorf("error does not name status %d: %q", status, msg)
				}
				if !strings.Contains(msg, string(preset)) {
					t.Errorf("error does not name the provider: %q", msg)
				}
			})
		}
	}
}

func TestFetchModels_NoBaseURL(t *testing.T) {
	for _, preset := range AllProviders {
		if _, err := FetchModels(context.Background(), http.DefaultClient, preset, "k", ""); err == nil {
			t.Errorf("%s: expected error for empty base URL", preset)
		}
	}
}

// TestModelsURL pins the one provider whose list does not live at
// base + "/models": OpenCode Console serves chat under /openai/v1 but keeps
// the catalogue at the gateway root.
func TestModelsURL(t *testing.T) {
	tests := []struct {
		name   string
		preset ProviderID
		base   string
		want   string
	}{
		{"ordinary provider", OpenAI, "https://api.openai.com/v1", "https://api.openai.com/v1/models"},
		{"opencode console", Opencode, "https://opencode.ai/inference/openai/v1", "https://opencode.ai/inference/v1/models"},
		{"opencode custom proxy keeps its base", Opencode, "http://127.0.0.1:8080/v1", "http://127.0.0.1:8080/v1/models"},
		{"trailing slash", Anthropic, "https://api.anthropic.com/v1/", "https://api.anthropic.com/v1/models"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := modelsURL(tc.preset, tc.base); got != tc.want {
				t.Fatalf("modelsURL(%q, %q) = %q, want %q", tc.preset, tc.base, got, tc.want)
			}
		})
	}
}

// TestOpencodePresetIsCurrent locks the Console contract: OpenAI chat
// completions under /inference/openai/v1, bare model ids, and a cheap default.
func TestOpencodePresetIsCurrent(t *testing.T) {
	if got := Opencode.BaseURL(); got != "https://opencode.ai/inference/openai/v1" {
		t.Errorf("base URL = %q", got)
	}
	if got := Opencode.DefaultModel(); got != "gpt-5-nano" {
		t.Errorf("default model = %q", got)
	}
	for _, m := range Opencode.BuiltinModels() {
		if strings.HasPrefix(m, "opencode/") {
			t.Errorf("built-in model %q keeps OpenCode's config prefix; the API wants a bare id", m)
		}
	}
}

// TestFetchModels_CancelledContext proves the caller's ctx reaches the wire.
func TestFetchModels_CancelledContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"m1"}]}`))
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := FetchModels(ctx, srv.Client(), OpenAI, "k", srv.URL); err == nil {
		t.Fatal("expected error from cancelled context")
	}
}
