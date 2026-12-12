package mech

import (
	"errors"
	"testing"
)

// The cache survives a restart and keeps only sane entries: unknown
// providers and blank/duplicate ids are dropped on save and load.
func TestModelCacheRoundTrip(t *testing.T) {
	useTempStore(t)

	in := ModelCache{
		OpenAI: []ModelInfo{
			{ID: "gpt-live-1", Context: 128000, Efforts: []Effort{EffortLow, EffortHigh}},
			{ID: "gpt-live-1"}, // duplicate
			{ID: ""},           // blank
			{ID: "gpt-live-2"},
		},
		ProviderID("bogus"): {{ID: "nope"}},
		Offline:             {{ID: "nope"}},
	}
	if err := SaveModelCache(in); err != nil {
		t.Fatalf("SaveModelCache: %v", err)
	}
	got := LoadModelCache()
	if len(got[OpenAI]) != 2 || got[OpenAI][0].ID != "gpt-live-1" || got[OpenAI][1].ID != "gpt-live-2" {
		t.Fatalf("cached OpenAI = %+v, want the two deduped ids", got[OpenAI])
	}
	if got[OpenAI][0].Context != 128000 || len(got[OpenAI][0].Efforts) != 2 {
		t.Fatalf("cached metadata lost: %+v", got[OpenAI][0])
	}
	if _, ok := got[ProviderID("bogus")]; ok {
		t.Fatal("unknown provider kept in cache")
	}
	if _, ok := got[Offline]; ok {
		t.Fatal("offline kept in cache")
	}
}

// Boot hydration: the picker must offer last launch's fetched list before
// any network fetch happens this launch.
func TestApplyModelCacheHydratesPicker(t *testing.T) {
	useTempStore(t)

	a := NewApp(NewOfflineRuntime(), nil, "proj")
	a.ApplyModelCache(ModelCache{
		OpenAI: []ModelInfo{
			{ID: "gpt-cached", Context: 999000},
			{ID: "gpt-other", Efforts: []Effort{EffortLow}},
		},
	})
	choices := a.ModelChoices(OpenAI)
	if len(choices) != 2 || choices[0] != "gpt-cached" {
		t.Fatalf("ModelChoices after hydration = %v, want cached ids", choices)
	}
	if got := a.modelContexts[modelKey(OpenAI, "gpt-cached")]; got != 999000 {
		t.Fatalf("cached context window = %d, want 999000", got)
	}
	if sup := a.SupportedEfforts(OpenAI, "gpt-other"); len(sup) != 1 || sup[0] != EffortLow {
		t.Fatalf("cached efforts = %v, want [low]", sup)
	}

	// A fresher fetch this session always wins over the cache.
	a.SetModelInfoQuiet(OpenAI, []ModelInfo{{ID: "gpt-fresh"}}, nil)
	if choices := a.ModelChoices(OpenAI); len(choices) != 1 || choices[0] != "gpt-fresh" {
		t.Fatalf("ModelChoices after fresh fetch = %v, want [gpt-fresh]", choices)
	}
}

// A successful fetch mirrors itself to disk (and a failed one must not
// overwrite the last good catalog), without touching the status line.
func TestFetchPersistsToModelCache(t *testing.T) {
	useTempStore(t)

	a := NewApp(NewOfflineRuntime(), nil, "proj")
	a.status = "keep me"
	a.SetModelInfoQuiet(OpenAI, []ModelInfo{{ID: "gpt-persisted", Context: 42000}}, nil)
	if a.status != "keep me" {
		t.Fatalf("quiet fetch changed status to %q", a.status)
	}
	got := LoadModelCache()
	if len(got[OpenAI]) != 1 || got[OpenAI][0].ID != "gpt-persisted" || got[OpenAI][0].Context != 42000 {
		t.Fatalf("persisted cache = %+v", got[OpenAI])
	}

	a.SetModelInfoQuiet(OpenAI, nil, errors.New("fetch failed"))
	if got := LoadModelCache(); len(got[OpenAI]) != 1 || got[OpenAI][0].ID != "gpt-persisted" {
		t.Fatalf("failed fetch overwrote cache: %+v", got[OpenAI])
	}
}
