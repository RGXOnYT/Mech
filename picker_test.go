package mech

import "testing"

// withKey makes OpenAI selectable in the picker, which only lists providers
// that already have a key (a keyless entry would dead-end into a key prompt).
func withKey(t *testing.T) {
	t.Helper()
	t.Setenv("OPENAI_API_KEY", "sk-test-not-a-real-key")
}

// cursorProvider is the provider the picker cursor is on, which is not the
// same as the running runtime's provider.
func cursorProvider(a *App) ProviderID {
	p, _, _ := a.PickerDraft()
	return p
}

// providerIndex is the row of a provider in the picker's provider list.
func providerIndex(a *App, want ProviderID) int {
	for i, p := range a.availableProviders() {
		if p == want {
			return i
		}
	}
	return -1
}

// cursorOnOpenAI walks the provider cursor onto OpenAI and returns the effects
// of the move, so the test can assert that a live fetch was requested.
func cursorOnOpenAI(t *testing.T, a *App) []Command {
	t.Helper()
	for i := 0; i < len(AllProviders)+1; i++ {
		if cursorProvider(a) == OpenAI {
			return nil
		}
		cmds := a.SetPickerRow(0, a.PickerIndex(0)+1)
		if cursorProvider(a) == OpenAI {
			return cmds
		}
	}
	t.Fatalf("could not reach OpenAI in the provider list")
	return nil
}

func requireSection(t *testing.T, a *App, want int) {
	t.Helper()
	if got := a.PickerSection(); got != want {
		t.Fatalf("picker section = %d, want %d", got, want)
	}
}

// The requested flow, end to end: landing on a keyed provider asks the host
// for its live models, the live list is what the picker shows, and applying
// commits the model AND the effort together.
func TestModelPickerFetchesLiveModelsThenAppliesModelAndEffort(t *testing.T) {
	withKey(t)
	a := NewApp(NewMockRuntime(), nil, "proj")
	t.Cleanup(a.Runtime().Close)

	// A live list that the built-ins do not contain, so we can prove the
	// fetched list is what actually gets shown and applied.
	live := []string{"zzz-imaginary-9", "another-live-model"}

	a.openPicker()
	requireSection(t, a, 0)

	// Landing the cursor on a keyed provider must ask the host for its models.
	cmds := cursorOnOpenAI(t, a)
	if len(cmds) == 0 || cmds[0].Kind != EffectFetchModels {
		t.Fatalf("selecting a keyed provider must trigger a live fetch, got %+v", cmds)
	}
	if cmds[0].Provider != OpenAI {
		t.Errorf("fetch target = %q, want %q", cmds[0].Provider, OpenAI)
	}

	// The host answers. The picker must show the LIVE list, not the built-ins.
	a.SetModels(OpenAI, live, nil)
	requireSection(t, a, 1)
	if cursorProvider(a) != OpenAI {
		t.Fatalf("arriving models moved the provider cursor to %q", cursorProvider(a))
	}
	if got := a.ModelChoices(cursorProvider(a)); got[0] != live[0] {
		t.Fatalf("model list = %v, want live list %v", got, live)
	}

	// Pick the second live model and the high effort, then apply.
	a.SetPickerRow(1, 1)
	if _, m, _ := a.PickerDraft(); m != live[1] {
		t.Fatalf("cursor on %q, want %q", m, live[1])
	}
	a.SetPickerRow(2, 2)
	if a.PickerIndex(2) != 2 {
		t.Fatalf("effort cursor = %d, want High (index 2)", a.PickerIndex(2))
	}

	a.ApplyPickerSelection()
	if a.CurrentModel() != live[1] {
		t.Errorf("applied model = %q, want the selected live model %q", a.CurrentModel(), live[1])
	}
	if a.Effort() != EffortHigh {
		t.Errorf("applied effort = %v, want High", a.Effort())
	}
}

// Switching provider must re-anchor the model cursor and refetch, otherwise
// the highlight points into the previous provider's list.
func TestSwitchingProviderRefetchesAndReanchorsModel(t *testing.T) {
	withKey(t)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test-not-real")
	a := NewApp(NewMockRuntime(), nil, "proj")
	t.Cleanup(a.Runtime().Close)

	a.openPicker()
	cursorOnOpenAI(t, a)
	a.SetModels(OpenAI, []string{"alpha", "beta", "gamma", "delta"}, nil)
	requireSection(t, a, 1)

	// Park the cursor deep in the model list.
	for i := 0; i < 3; i++ {
		a.SetPickerRow(1, a.PickerIndex(1)+1)
	}
	deep := a.PickerIndex(1)
	if deep == 0 {
		t.Fatal("expected to move off the first model")
	}

	// Move the provider cursor: the model cursor must re-anchor and refetch.
	cmds := a.SetPickerRow(0, a.PickerIndex(0)+1)
	if len(cmds) == 0 || cmds[0].Kind != EffectFetchModels {
		t.Fatalf("moving the provider cursor must refetch, got %+v", cmds)
	}
	if a.PickerIndex(1) != 0 {
		t.Errorf("model cursor = %d, must re-anchor to 0 on provider change (was %d)",
			a.PickerIndex(1), deep)
	}
}

// A filtered model list sends the model's name, not the row's visible index:
// that index points into the unfiltered list and drafts a different model.
func TestSetPickerModelByNameIgnoresListPosition(t *testing.T) {
	a := NewApp(NewMockRuntime(), nil, "proj")
	t.Cleanup(a.Runtime().Close)
	a.openPicker()

	for i := 0; i < len(AllProviders)+1 && cursorProvider(a) != Ollama; i++ {
		a.SetPickerRow(0, a.PickerIndex(0)+1)
	}
	if cursorProvider(a) != Ollama {
		t.Fatalf("could not reach Ollama, cursor on %q", cursorProvider(a))
	}

	choices := a.ModelChoices(Ollama)
	if len(choices) < 2 {
		t.Fatalf("Ollama offered %d models, need at least 2", len(choices))
	}
	target := choices[len(choices)-1]
	a.SetPickerModel(target)
	if _, got, _ := a.PickerDraft(); got != target {
		t.Fatalf("draft model = %q, want %q", got, target)
	}
	if a.PickerIndex(1) != len(choices)-1 {
		t.Fatalf("model cursor = %d, want %d", a.PickerIndex(1), len(choices)-1)
	}

	before := a.PickerIndex(1)
	a.SetPickerModel("not-a-real-model")
	if a.PickerIndex(1) != before {
		t.Fatalf("an unknown name moved the cursor to %d", a.PickerIndex(1))
	}
}

// The model cursor must always land inside the list actually being shown,
// even when seeded from a provider with a different number of models.
func TestModelCursorStaysInRangeAcrossProviders(t *testing.T) {
	withKey(t)
	a := NewApp(NewMockRuntime(), nil, "proj")
	t.Cleanup(a.Runtime().Close)
	a.SetModels(OpenAI, []string{"m1", "m2", "m3", "m4", "m5", "m6", "m7"}, nil)

	a.openPicker()
	for i := 0; i < 6; i++ {
		a.SetPickerRow(1, a.PickerIndex(1)+1)
	}
	// Walk every provider; the draft must never panic or leave the list.
	for i := 0; i < len(AllProviders)+2; i++ {
		a.SetPickerRow(0, a.PickerIndex(0)+1)
		_, model, _ := a.PickerDraft()
		choices := a.ModelChoices(cursorProvider(a))
		if len(choices) == 0 {
			continue
		}
		found := false
		for _, c := range choices {
			if c == model {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("drafted model %q is not in the shown list %v", model, choices)
		}
	}
}
