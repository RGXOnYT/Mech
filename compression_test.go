package mech

import "testing"

// The auto-compression trigger is the one place the app decides to drop older
// turns, so its thresholds are pinned: a 10k floor, 5% free under 128k, 8%
// free under 199k, and only the floor for larger windows.
func TestCompressionDue(t *testing.T) {
	policy := CompressionSettings{Auto: true, Floor: 10000, PctSmall: 5, PctMid: 8}
	cases := []struct {
		name  string
		used  int
		limit int
		want  bool
	}{
		{"floor reached on a large window", 190001, 200000, true},
		{"floor not reached on a large window", 185000, 200000, false},
		{"8 percent reserve on a 131k window", 120587, 131072, true},
		{"outside the 8 percent reserve", 120000, 131072, false},
		{"8 percent reserve at exactly 128k", 118000, 128000, true},
		{"outside 8 percent at exactly 128k", 117759, 128000, false},
		{"5 percent reserve under 128k", 95000, 100000, true},
		{"outside the 5 percent reserve", 94999, 100000, false},
		{"an empty window never compresses", 0, 128000, false},
		{"an unknown window never compresses", 100, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := &LiveRuntime{compression: policy}
			if got := l.compressionDue(tc.used, tc.limit); got != tc.want {
				t.Fatalf("compressionDue(%d, %d) = %v, want %v", tc.used, tc.limit, got, tc.want)
			}
		})
	}

	l := &LiveRuntime{compression: CompressionSettings{Auto: false, Floor: 10000}}
	if l.compressionDue(199000, 200000) {
		t.Fatal("auto-compression off must never fire")
	}
}

func TestContextWindowFor(t *testing.T) {
	cases := map[string]int{
		"":                                   128000,
		"claude-sonnet-4":                    200000,
		"gemini-2.5-pro":                     1000000,
		"gpt-4o":                             128000,
		"gpt-4.1-mini":                       1000000,
		"gpt-3.5-turbo":                      16385,
		"o3-mini":                            200000,
		"qwen2.5-coder":                      131072,
		"deepseek-chat":                      128000,
		"baidu/ernie-5.5-flash-preview:free": 1024000,
		"ernie-light-dt-1.0-intl":            1024000,
		"some-unknown-model-id":              128000,
	}
	for model, want := range cases {
		if got := ContextWindowFor(model); got != want {
			t.Errorf("ContextWindowFor(%q) = %d, want %d", model, got, want)
		}
	}
}

// A window the provider reported must win over the id-based guess: the same
// model id can carry a different window on a different provider.
func TestReportedContextWindowWinsOverTheEstimate(t *testing.T) {
	keys := map[ProviderID]string{OpenRouter: "sk-test-not-real"}
	rt, err := NewLiveRuntime(keys, OpenRouter, "baidu/ernie-5.5-flash-preview:free", EffortMedium, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := rt.ContextLimit(); got != 1_024_000 {
		t.Fatalf("estimated window = %d, want 1,024,000", got)
	}
	if err := rt.SetTarget(OpenRouter, "some-future-model"); err != nil {
		t.Fatal(err)
	}
	if got := rt.ContextLimit(); got != 128_000 {
		t.Fatalf("unknown model window = %d, want the 128k fallback", got)
	}
	rt.SetContextWindows(map[string]int{modelKey(OpenRouter, "some-future-model"): 2_000_000})
	if got := rt.ContextLimit(); got != 2_000_000 {
		t.Fatalf("reported window = %d, want 2,000,000", got)
	}
}

// The app must pass a fetched model's reported window to the live runtime that
// draws the meter, so the display and the compressor agree.
func TestSetModelInfoFeedsTheRuntimeWindow(t *testing.T) {
	a := NewApp(NewFakeRuntime(), nil, "proj")
	keys := map[ProviderID]string{OpenRouter: "sk-test-not-real"}
	rt, err := NewLiveRuntime(keys, OpenRouter, "some-future-model", EffortMedium, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.SetRuntime(rt)
	a.SetModelInfo(OpenRouter, []ModelInfo{{ID: "some-future-model", Context: 2_000_000}}, nil)
	if got := rt.ContextLimit(); got != 2_000_000 {
		t.Fatalf("runtime window after SetModelInfo = %d, want 2,000,000", got)
	}
	if got := a.modelContexts[modelKey(OpenRouter, "some-future-model")]; got != 2_000_000 {
		t.Fatalf("stored window = %d, want 2,000,000", got)
	}
}
