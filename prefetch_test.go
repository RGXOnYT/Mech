package mech

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Launch must prefetch the catalog of every connected provider — saved key
// for the hosted ones, keyless local daemons included — and nothing else.
func TestBootCommandsPrefetchEveryConnectedProvider(t *testing.T) {
	cmds := bootCommandsFor(map[ProviderID]string{OpenAI: "sk-test"})
	got := map[ProviderID]bool{}
	for _, c := range cmds {
		if c.Kind != EffectFetchModels {
			t.Errorf("boot command kind = %v, want EffectFetchModels", c.Kind)
		}
		if !c.Quiet {
			t.Errorf("boot fetch for %s is not quiet; a launch prefetch must not open the picker", c.Provider)
		}
		got[c.Provider] = true
	}
	if !got[OpenAI] {
		t.Error("connected OpenAI missing from launch prefetch")
	}
	if !got[Ollama] {
		t.Error("keyless Ollama missing from launch prefetch")
	}
	for _, p := range []ProviderID{OpenRouter, Anthropic, Gemini, Opencode} {
		if got[p] {
			t.Errorf("unconnected %s in launch prefetch", p)
		}
	}
}

// A quiet fetch stores the list without touching focus; a loud one is the
// picker path and opens it. The launch prefetch is the quiet kind.
func TestHostFetchModelsQuietStoresWithoutOpeningPicker(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"gpt-live-1"},{"id":"gpt-live-2"}]}`)
	}))
	defer srv.Close()
	t.Setenv("MECH_BASE_URL", srv.URL)

	a := NewApp(NewOfflineRuntime(), nil, "proj")
	h := NewHost(a, a.Runtime())

	h.FetchModels(Command{Kind: EffectFetchModels, Provider: OpenAI, Quiet: true})
	choices := a.ModelChoices(OpenAI)
	if len(choices) != 2 || choices[0] != "gpt-live-1" || choices[1] != "gpt-live-2" {
		t.Fatalf("ModelChoices after quiet fetch = %v, want the fetched ids", choices)
	}
	if a.Focus() != FocusComposer {
		t.Fatalf("quiet fetch moved focus to %v; launch prefetch must stay invisible", a.Focus())
	}

	h.FetchModels(Command{Kind: EffectFetchModels, Provider: OpenAI})
	if a.Focus() != FocusModelPicker {
		t.Fatalf("loud fetch focus = %v, want the picker", a.Focus())
	}
}

// The picker must be able to say how a provider's catalog last landed —
// fetched ok at a time, or the provider's own failure — instead of
// silently presenting built-in fallbacks as the real list. And the full
// per-provider catalogs ride along only in the snapshot right after one
// changed, not in every 250ms poll.
func TestSnapshotCarriesFetchStatusAndCatalogsOnce(t *testing.T) {
	a := NewApp(NewOfflineRuntime(), nil, "proj")
	providerOf := func(snap Snapshot, id ProviderID) SnapProvider {
		for _, p := range snap.Providers {
			if p.ID == string(id) {
				return p
			}
		}
		t.Fatalf("provider %s missing from snapshot", id)
		return SnapProvider{}
	}

	a.SetModelInfoQuiet(OpenAI, []ModelInfo{{ID: "gpt-x"}}, nil)
	snap := a.Snapshot()
	sp := providerOf(snap, OpenAI)
	if sp.FetchAt == "" || sp.FetchErr != "" {
		t.Fatalf("after ok fetch: %+v, want fetchAt set and no error", sp)
	}
	if got := snap.ModelsByProvider["openai"]; len(got) != 1 || got[0] != "gpt-x" {
		t.Fatalf("ModelsByProvider = %v, want the just-stored catalog", snap.ModelsByProvider)
	}
	if again := a.Snapshot(); again.ModelsByProvider != nil {
		t.Fatalf("second snapshot resent catalogs: %v", again.ModelsByProvider)
	}

	a.SetModelInfoQuiet(OpenAI, nil, errors.New("openai: models request rejected: 401 Unauthorized"))
	sp = providerOf(a.Snapshot(), OpenAI)
	if !strings.Contains(sp.FetchErr, "401") {
		t.Fatalf("after failed fetch: %+v, want the 401 named", sp)
	}
	if sp.FetchAt != "" {
		t.Fatalf("failed fetch still claims a fetch time: %+v", sp)
	}
}
