package mech

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The 429 path: a rate-limited request is retried with the provider's own
// words in the transcript, a persistent limit is not retried forever, and the
// next prompt does not spend a request the provider just refused.

func testLiveRuntime(t *testing.T, client *http.Client) *LiveRuntime {
	t.Helper()
	rt, err := NewLiveRuntime(map[ProviderID]string{OpenRouter: "test-key"},
		OpenRouter, "openai/gpt-4o-mini", EffortLow, nil)
	if err != nil {
		t.Fatalf("NewLiveRuntime: %v", err)
	}
	if client != nil {
		rt.http = client
	}
	rt.retryBase = 2 * time.Millisecond // the backoff, not the behavior
	return rt
}

func chatJobFor(srv *httptest.Server) ChatJob {
	return BuildJob(OpenRouter, srv.URL, "openai/gpt-4o-mini", EffortLow, ModeAsk, "hi", nil, nil)
}

func TestRateLimitedRequestIsRetriedAndSucceeds(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if atomic.AddInt32(&calls, 1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"error":{"message":"Rate limit exceeded: free-models-per-day","code":429}}`)
			return
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"answer"}}]}`)
	}))
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	text, _, err := rt.postWithRetry("s1", "t1", chatJobFor(srv), OpenRouter, make(chan struct{}))
	if err != nil {
		t.Fatalf("a 429 followed by a 200 must succeed, got %v", err)
	}
	if text != "answer" {
		t.Fatalf("text = %q, want answer", text)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("provider saw %d requests, want 2 (one retry)", got)
	}

	if len(rt.events) != 1 {
		t.Fatalf("want one retry notice, got %d", len(rt.events))
	}
	notice := <-rt.events
	if notice.Kind != EvRunNotice {
		t.Fatalf("notice kind = %v, want EvRunNotice", notice.Kind)
	}
	for _, want := range []string{"HTTP 429", "free-models-per-day", "retrying"} {
		if !strings.Contains(notice.Text, want) {
			t.Fatalf("notice %q must contain %q", notice.Text, want)
		}
	}
}

func TestPersistentRateLimitNamesTheCauseAndStopsTrying(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		io.WriteString(w, `{"error":{"message":"Rate limit exceeded: free-models-per-day. Add 10 credits to unlock 1000 free model requests per day","code":429}}`)
	}))
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	_, _, err := rt.postWithRetry("s1", "t1", chatJobFor(srv), OpenRouter, make(chan struct{}))
	if err == nil {
		t.Fatal("a wall of 429s must fail the run")
	}
	for _, want := range []string{"OpenRouter", "HTTP 429", "free-models-per-day"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q must contain %q", err.Error(), want)
		}
	}
	if got := atomic.LoadInt32(&calls); got != maxRateLimitAttempts {
		t.Fatalf("provider saw %d requests, want %d (one retry, not a loop)", got, maxRateLimitAttempts)
	}

	// The next prompt must fail in the app's words, not with another request.
	before := atomic.LoadInt32(&calls)
	if _, err := rt.StartRun("s2", "hi", ModeAsk, nil); err == nil {
		t.Fatal("a prompt right after a 429 must be refused")
	} else if !strings.Contains(err.Error(), "try again") {
		t.Fatalf("refusal %q must say when to try again", err.Error())
	}
	if after := atomic.LoadInt32(&calls); after != before {
		t.Fatalf("refusal spent %d extra requests", after-before)
	}
	if left, _ := rt.cooldown(); left < minRateLimitCooldown-100*time.Millisecond {
		t.Fatalf("cooldown = %v, want at least %v after a 429", left, minRateLimitCooldown)
	}
}

func TestClientErrorIsNotRetried(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"message":"invalid model: openai/nope","code":400}}`)
	}))
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	_, _, err := rt.postWithRetry("s1", "t1", chatJobFor(srv), OpenRouter, make(chan struct{}))
	if err == nil || !strings.Contains(err.Error(), "invalid model: openai/nope") {
		t.Fatalf("error = %v, want the provider's message", err)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("a 400 was sent %d times, want 1", got)
	}
	if len(rt.events) != 0 {
		t.Fatalf("a 400 must not announce a retry, got %+v", <-rt.events)
	}
}

func TestErrorPayloadWithA200IsNamed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// OpenRouter does this when no endpoint can serve the chosen model.
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"error":{"message":"No endpoints found for openai/gpt-4o-mini","code":404}}`)
	}))
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	_, _, err := rt.postWithRetry("s1", "t1", chatJobFor(srv), OpenRouter, make(chan struct{}))
	if err == nil || !strings.Contains(err.Error(), "No endpoints found") {
		t.Fatalf("error = %v, want the provider's sentence, not \"no usable content\"", err)
	}
}

func TestLongRetryAfterIsNotSleptThrough(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
		io.WriteString(w, `{"error":{"message":"daily limit reached","code":429}}`)
	}))
	defer srv.Close()

	rt := testLiveRuntime(t, srv.Client())
	start := time.Now()
	_, _, err := rt.postWithRetry("s1", "t1", chatJobFor(srv), OpenRouter, make(chan struct{}))
	if err == nil || !strings.Contains(err.Error(), "asked for a") {
		t.Fatalf("error = %v, want the requested pause named", err)
	}
	if time.Since(start) > maxRetryWait {
		t.Fatalf("the run slept on a 120s pause")
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("%d requests, want 1", got)
	}
	if left, _ := rt.cooldown(); left <= 0 || left > maxCooldown {
		t.Fatalf("cooldown = %v, want a pause bounded by %v", left, maxCooldown)
	}
}

func TestProviderMessageExtraction(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"openai shape", `{"error":{"message":"quota exceeded"}}`, "quota exceeded"},
		{"bare message", `{"message":"gateway says slow down"}`, "gateway says slow down"},
		{"no message", `{"error":{"code":429}}`, ""},
		{"empty object", `{}`, ""},
		{"not json", "upstream connect error\n  reset", "upstream connect error reset"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := providerMessage([]byte(c.body)); got != c.want {
				t.Fatalf("providerMessage(%q) = %q, want %q", c.body, got, c.want)
			}
		})
	}
}

func TestProviderMessageIsClipped(t *testing.T) {
	long := strings.Repeat("x", maxMessage*2)
	got := providerMessage([]byte(long))
	if len([]rune(got)) != maxMessage+1 || !strings.HasSuffix(got, "…") {
		t.Fatalf("a %d-char message became %d runes, want %d plus ellipsis", len(long), len([]rune(got)), maxMessage)
	}
}

func TestRetryAfterParsing(t *testing.T) {
	h := http.Header{}
	if got := retryAfter(h); got != 0 {
		t.Fatalf("absent Retry-After = %v, want 0", got)
	}
	h.Set("Retry-After", "3")
	if got := retryAfter(h); got != 3*time.Second {
		t.Fatalf("Retry-After: 3 = %v, want 3s", got)
	}
	h.Set("Retry-After", "soon")
	if got := retryAfter(h); got != 0 {
		t.Fatalf("junk Retry-After = %v, want 0", got)
	}
	h.Set("Retry-After", time.Now().Add(30*time.Second).UTC().Format(http.TimeFormat))
	if got := retryAfter(h); got <= 0 || got > 30*time.Second {
		t.Fatalf("HTTP-date Retry-After = %v, want between 0 and 30s", got)
	}
}

// A provider with a low balance says how many tokens it can pay for. The
// runtime has to read that number, or the run dies on a message it could have
// answered.
func TestAffordableTokensIsReadFromTheProvidersMessage(t *testing.T) {
	msg := "This request requires more credits, or fewer max_tokens. " +
		"You requested up to 2000 tokens, but can only afford 222. " +
		"To increase, visit https://openrouter.ai/settings/credits"
	if got := affordableTokens(msg); got != 222 {
		t.Errorf("affordableTokens = %d, want 222", got)
	}
	for _, bad := range []string{
		"", "can only afford 0 tokens", "can only afford many tokens",
		"You requested up to 2000 tokens",
	} {
		if got := affordableTokens(bad); got != 0 {
			t.Errorf("affordableTokens(%q) = %d, want 0", bad, got)
		}
	}
}

// Asking for less must reach the wire, in every protocol's own shape.
func TestCapMaxTokensLowersTheAnswerBudget(t *testing.T) {
	oa := obj(t, BuildJob(OpenAI, "https://x", "m", EffortHigh, ModeAsk, "hi", nil, nil).Body, "body")
	if cur, _ := oa["max_tokens"].(int); cur <= 500 {
		t.Fatalf("the high effort plan should ask for more than 500, got %d", cur)
	}
	job := capMaxTokens(ChatJob{Body: oa}, 500)
	body := obj(t, job.Body, "body")
	if got, _ := body["max_tokens"].(int); got != 500 {
		t.Errorf("openai max_tokens = %d, want 500", got)
	}

	an := obj(t, BuildJob(Anthropic, "https://x", "m", EffortHigh, ModeAsk, "hi", nil, nil).Body, "body")
	job = capMaxTokens(ChatJob{Body: an}, 700)
	if got, _ := obj(t, job.Body, "body")["max_tokens"].(int); got != 700 {
		t.Errorf("anthropic max_tokens = %d, want 700", got)
	}

	gm := obj(t, BuildJob(Gemini, "https://x", "m", EffortHigh, ModeAsk, "hi", nil, nil).Body, "body")
	job = capMaxTokens(ChatJob{Body: gm}, 600)
	gen := obj(t, obj(t, job.Body, "body")["generationConfig"], "gen")
	if got, _ := gen["maxOutputTokens"].(int); got != 600 {
		t.Errorf("gemini maxOutputTokens = %d, want 600", got)
	}
}

// A cap never raises the budget it finds.
func TestCapMaxTokensOnlyEverLowers(t *testing.T) {
	oa := obj(t, BuildJob(OpenAI, "https://x", "m", EffortLow, ModeAsk, "hi", nil, nil).Body, "body")
	job := capMaxTokens(ChatJob{Body: oa}, 100000)
	if got, _ := obj(t, job.Body, "body")["max_tokens"].(int); got != 800 {
		t.Errorf("max_tokens = %d, want the original 800", got)
	}
}
