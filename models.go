package mech

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// anthropicVersion is the API version header Anthropic requires on every call.
const anthropicVersion = "2023-06-01"

// ModelInfo is one model a provider offers. Context is the window the
// provider reported, in tokens; zero means it did not report one and callers
// fall back to the id-based estimate.
type ModelInfo struct {
	ID      string `json:"id"`
	Context int    `json:"context,omitempty"`
	// Efforts is the effort levels the provider reported for this model
	// (live, from its /models payload). Empty means unknown: callers keep
	// the old behaviour of offering/sending every level.
	Efforts []Effort `json:"efforts,omitempty"`
}

// FetchModels returns the provider's live model ids, fetched from
// baseURL + "/models". One GET, no retries — the caller decides what to do
// when the network or the key is bad.
//
// baseURL is passed in rather than read from preset.BaseURL() so custom
// servers (proxies) work without touching the frozen preset table.
func FetchModels(ctx context.Context, client *http.Client, preset ProviderID, key, baseURL string) ([]string, error) {
	infos, err := FetchModelInfo(ctx, client, preset, key, baseURL)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(infos))
	for _, m := range infos {
		out = append(out, m.ID)
	}
	return out, nil
}

// FetchModelInfo is FetchModels with the provider's reported context windows
// attached. OpenRouter publishes context_length for every model; Gemini
// publishes inputTokenLimit. OpenAI and Anthropic do not, so those rows keep
// a zero Context and the estimate in ContextWindowFor still applies.
func FetchModelInfo(ctx context.Context, client *http.Client, preset ProviderID, key, baseURL string) ([]ModelInfo, error) {
	if baseURL == "" {
		return nil, fmt.Errorf("%s: no base URL to list models from", preset)
	}
	u, err := url.Parse(modelsURL(preset, baseURL))
	if err != nil {
		return nil, fmt.Errorf("%s: bad base URL: %v", preset, err)
	}
	if preset.Protocol() == ProtoGemini && key != "" {
		// Gemini authenticates by query param, not header.
		q := u.Query()
		q.Set("key", key)
		u.RawQuery = q.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", preset, err)
	}
	req.Header.Set("Accept", "application/json")
	switch preset.Protocol() {
	case ProtoAnthropic:
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", anthropicVersion)
	case ProtoOpenAI:
		if key != "" { // a keyless request sends no auth at all
			req.Header.Set("Authorization", "Bearer "+key)
		}
	} // ProtoGemini authenticates via ?key= above, never a header

	resp, err := client.Do(req)
	if err != nil {
		// *url.Error echoes the full URL, and for Gemini that URL carries the
		// key. Unwrap to the cause so the key can't leak into the UI/logs.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("%s: models request failed: %w", preset, err)
	}
	defer resp.Body.Close()

	// Name the status so the UI can tell 401/403 (bad key) from 5xx (provider
	// down) — but never the URL or key.
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("%s: models request rejected: %s", preset, resp.Status)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("%s: reading models response: %w", preset, err)
	}
	return parseModelInfo(preset, body), nil
}

// modelsURL is the endpoint that lists a provider's models. Almost every
// provider serves it at base + "/models". OpenCode Console is the exception:
// chat completions live under /inference/openai/v1, while the list lives at
// /inference/v1/models. A custom MECH_BASE_URL is left alone so proxies keep
// the usual base + "/models" shape.
func modelsURL(preset ProviderID, baseURL string) string {
	base := strings.TrimSuffix(strings.TrimSpace(baseURL), "/")
	if preset == Opencode && strings.HasSuffix(base, "/openai/v1") {
		base = strings.TrimSuffix(base, "/openai/v1") + "/v1"
	}
	return base + "/models"
}

// modelRow is one entry in a /models response. Providers name the context
// field differently, so every shape is accepted and the first non-zero wins.
type modelRow struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	ContextLength   int    `json:"context_length"`
	ContextWindow   int    `json:"context_window"`
	InputTokenLimit int    `json:"inputTokenLimit"`
	// Effort hints, live from the provider: OpenRouter reports
	// supported_parameters (incl. "reasoning") and, on newer rows,
	// reasoning.supported_effort_levels. Other providers report neither.
	SupportedParameters []string `json:"supported_parameters"`
	Reasoning           *struct {
		SupportedEffortLevels []string `json:"supported_effort_levels"`
	} `json:"reasoning"`
	TopProvider struct {
		ContextLength int `json:"context_length"`
	} `json:"top_provider"`
}

// effortsFor resolves a row's reported effort levels. Unknown stays empty.
func (r modelRow) efforts() []Effort {
	if r.Reasoning != nil && len(r.Reasoning.SupportedEffortLevels) > 0 {
		seen := map[Effort]bool{}
		var out []Effort
		for _, lv := range r.Reasoning.SupportedEffortLevels {
			if e, ok := effortFromLevel(lv); ok && !seen[e] {
				seen[e] = true
				out = append(out, e)
			}
		}
		return sortedEfforts(out)
	}
	for _, p := range r.SupportedParameters {
		switch p {
		case "reasoning", "reasoning_effort", "reasoning.effort":
			return []Effort{EffortLow, EffortMedium, EffortHigh, EffortXHigh}
		}
	}
	return nil
}

func effortFromLevel(s string) (Effort, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "low":
		return EffortLow, true
	case "med", "medium":
		return EffortMedium, true
	case "high":
		return EffortHigh, true
	case "xhigh":
		return EffortXHigh, true
	case "max":
		return EffortMax, true
	}
	return EffortMedium, false
}

func sortedEfforts(in []Effort) []Effort {
	out := []Effort{}
	for _, e := range AllEfforts {
		for _, v := range in {
			if v == e {
				out = append(out, e)
			}
		}
	}
	return out
}

// parseModelInfo pulls ids and reported context windows out of a provider's
// /models payload. It is pure so the per-provider shapes can be tested
// without a network.
//
// OpenAI-compatible providers and Anthropic send {"data":[{"id":...}]};
// some providers use "name" rather than "id"; Gemini sends
// {"models":[{"name":"models/...", "inputTokenLimit":...}]} and the chat API
// wants that id without the "models/" prefix. Unknown or malformed payloads
// yield an empty list — the caller falls back to BuiltinModels.
func parseModelInfo(preset ProviderID, body []byte) []ModelInfo {
	var payload struct {
		Data   []modelRow `json:"data"`
		Models []modelRow `json:"models"`
	}
	out := []ModelInfo{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return out
	}
	rows := payload.Data
	if len(rows) == 0 {
		rows = payload.Models
	}
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		id := row.ID
		if id == "" {
			id = row.Name
		}
		if preset == Gemini {
			id = strings.TrimPrefix(id, "models/")
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, ModelInfo{ID: id, Context: row.context(), Efforts: row.efforts()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// context returns the window the provider reported for this row, or zero.
func (r modelRow) context() int {
	for _, n := range []int{r.ContextLength, r.ContextWindow, r.InputTokenLimit, r.TopProvider.ContextLength} {
		if n > 0 {
			return n
		}
	}
	return 0
}

// parseModelList is the ids-only view used by the older callers and tests.
func parseModelList(preset ProviderID, body []byte) []string {
	infos := parseModelInfo(preset, body)
	out := make([]string, 0, len(infos))
	for _, m := range infos {
		out = append(out, m.ID)
	}
	return out
}
