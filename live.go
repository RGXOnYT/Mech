package mech

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ApprovalTimeout is how long a tool gate waits before failing closed.
const ApprovalTimeout = 60 * time.Second

// LiveRuntime talks to a real provider and executes tools on the real
// filesystem.
type LiveRuntime struct {
	http      *http.Client
	keys      map[ProviderID]string
	mu        sync.RWMutex
	target    LiveTarget
	events    chan Event
	registry  *RunRegistry
	workspace *Workspace
	rate      *RateLimit

	// blockedUntil/blockedWhy remember a 429 across runs. Without it the next
	// prompt is another request at the provider that just said "slow down".
	blockedUntil time.Time
	blockedWhy   string

	// retryBase is the first backoff pause before a retry (doubled each time).
	// A field rather than a constant so tests do not sleep for seconds.
	retryBase time.Duration

	// outputCap is the smallest answer budget the provider has shown it can
	// pay for. A low balance answers with an empty or truncated reply; asking
	// for less turns that failure into a working run.
	outputCap int

	// usage is the estimated tokens spent per session, for the budget.
	usage map[string]int

	// context is the estimated size of the most recent request per session,
	// which is what the context meter shows. usage is cumulative; this is
	// "how full is the window right now".
	context map[string]int

	// contexts maps "provider/model" to the window the provider reported in
	// its /models response. It wins over the id-based estimate, because a
	// vendor name is a guess and a reported number is not.
	contexts map[string]int

	// modelEfforts maps "provider/model" to the effort levels the provider
	// reported for that model in its /models response.
	modelEfforts map[string][]Effort

	// compression is the auto-compression policy, refreshed from settings.
	compression CompressionSettings

	// skills is the app's skill store behind the skill tools; nil when the
	// runtime was built without an app (tests, headless library use).
	skills SkillManager

	// cron is the app's cron store/scheduler behind the cronjob tool.
	cron CronRunner
}

// RateLimit is what a provider says about its remaining quota. Providers send
// it in different headers, so the names are matched loosely and only the
// numbers are trusted.
type RateLimit struct {
	Limit     int
	Remaining int
	Reset     string
}

// rateLimit returns the last quota report, or nil when the provider sent none.
func (l *LiveRuntime) rateLimit() *RateLimit {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.rate == nil {
		return nil
	}
	r := *l.rate
	return &r
}

// captureRate reads whatever quota headers the provider sent. It matches on
// substrings rather than a per-provider table: "x-ratelimit-limit-requests",
// "anthropic-ratelimit-requests-limit" and friends all land correctly.
func (l *LiveRuntime) captureRate(h http.Header) {
	var limit, remaining int
	reset := ""
	for name, values := range h {
		if len(values) == 0 {
			continue
		}
		low := strings.ToLower(name)
		if !strings.Contains(low, "ratelimit") {
			continue
		}
		value := values[0]
		switch {
		case strings.Contains(low, "remaining"):
			remaining = atoiSafe(value)
		case strings.Contains(low, "reset"):
			reset = value
		case strings.Contains(low, "limit"):
			limit = atoiSafe(value)
		}
	}
	if limit == 0 && remaining == 0 && reset == "" {
		return
	}
	l.mu.Lock()
	l.rate = &RateLimit{Limit: limit, Remaining: remaining, Reset: reset}
	l.mu.Unlock()
}

// atoiSafe parses a header integer, returning 0 for anything else.
func atoiSafe(s string) int {
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// Retry policy for one chat request. A 429 or a 5xx is often transient; a 400
// is not, and retrying it only wastes the operator's quota. Transient
// failures retry on the ladder in retryDelay (1s, 2s, 4s, 8s, 16s, then
// +1s steps) up to maxAttempts; a provider-asked pause over maxRetryWait
// is never slept through in-run — it becomes a cooldown instead.
const (
	maxAttempts  = 12
	maxRetryWait = 20 * time.Second
	maxCooldown  = 60 * time.Second

	// A 429 gets one short retry, not a patient loop: a daily cap answered the
	// same way three times is just three requests on the operator's ledger.
	maxRateLimitAttempts = 2
	maxRateLimitWait     = 10 * time.Second
	minRateLimitCooldown = 5 * time.Second

	// creditWait is how long to wait when the provider says an earlier
	// request of ours is still in flight and the balance only allows one at a
	// time.
	creditWait = 6 * time.Second
)

// apiError is a provider failure worth naming. The provider's own sentence is
// kept: "HTTP 429" alone does not tell an operator whether the key is out of
// credits, the model is crowded, or a daily limit is spent.
type apiError struct {
	provider   ProviderID
	status     int // 0 for a transport failure or a 2xx with no usable content
	message    string
	retryAfter time.Duration
	network    bool
	// empty marks a reply that arrived but held nothing usable: the provider
	// cut the answer short. Asking for a smaller answer is worth a try.
	empty bool
	// partial marks a stream that died after some text already reached the
	// transcript. Retrying would print the answer twice, so it never is.
	partial bool
}

func (e *apiError) Error() string {
	label := e.provider.Label()
	if e.network {
		return fmt.Sprintf("%s could not be reached: %s", label, e.message)
	}
	if e.status == 0 {
		if e.message != "" {
			return fmt.Sprintf("%s: %s", label, e.message)
		}
		return label + " returned no usable content"
	}
	if e.message != "" {
		return fmt.Sprintf("%s returned HTTP %d: %s", label, e.status, e.message)
	}
	return fmt.Sprintf("%s returned HTTP %d", label, e.status)
}

// retryable reports whether sending the identical request again can succeed.
func (e *apiError) retryable() bool {
	if e.partial {
		return false
	}
	if e.network {
		return true
	}
	switch e.status {
	case http.StatusRequestTimeout, http.StatusConflict, http.StatusTooEarly, http.StatusTooManyRequests:
		return true
	}
	return e.status >= 500
}

// maxMessage keeps a provider's error prose in one readable row.
const maxMessage = 300

// providerMessage pulls the provider's own error sentence out of a response.
// OpenAI, OpenRouter, Anthropic and Gemini all nest it at error.message; some
// gateways send {"message":...}; proxies may send text or HTML, which is
// flattened to one short line rather than dumped into the transcript.
func providerMessage(body []byte) string {
	var payload struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &payload) == nil {
		if m := strings.TrimSpace(payload.Error.Message); m != "" {
			return clipMessage(m)
		}
		if m := strings.TrimSpace(payload.Message); m != "" {
			return clipMessage(m)
		}
		// Valid JSON with no message is a shape we do not know; guessing at
		// its contents would put noise in the transcript.
		return ""
	}
	return clipMessage(strings.Join(strings.Fields(string(body)), " "))
}

func clipMessage(s string) string {
	r := []rune(s)
	if len(r) <= maxMessage {
		return s
	}
	return string(r[:maxMessage]) + "…"
}

// retryAfter reads Retry-After, which is either a number of seconds or an
// HTTP date. Zero means the provider did not say; the caller backs off itself.
func retryAfter(h http.Header) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

// block remembers a rate limit so the next prompt fails fast, in the app's own
// words, instead of spending another request to be told the same thing.
func (l *LiveRuntime) block(d time.Duration, why string) {
	if d <= 0 {
		return
	}
	if d > maxCooldown {
		d = maxCooldown
	}
	l.mu.Lock()
	l.blockedUntil = time.Now().Add(d)
	l.blockedWhy = why
	l.mu.Unlock()
}

// Cooldown reports a provider-imposed pause, so the composer can refuse a
// prompt without first echoing it into the transcript.
func (l *LiveRuntime) Cooldown() (time.Duration, string) { return l.cooldown() }

// cooldown reports the remaining rate-limit pause, if one is in force.
func (l *LiveRuntime) cooldown() (time.Duration, string) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	left := time.Until(l.blockedUntil)
	if l.blockedUntil.IsZero() || left <= 0 {
		return 0, ""
	}
	return left, l.blockedWhy
}

// NewLiveRuntime builds a runtime. The workspace is the tool sandbox; nil
// disables tools rather than defaulting to some ambient directory.
func NewLiveRuntime(keys map[ProviderID]string, preset ProviderID, model string, effort Effort, ws *Workspace) (*LiveRuntime, error) {
	if preset == Offline {
		return nil, errors.New("offline is not a live provider")
	}
	if preset.NeedsKey() && keys[preset] == "" {
		return nil, fmt.Errorf("%s needs an API key", preset.Label())
	}
	copied := make(map[ProviderID]string, len(keys))
	for k, v := range keys {
		copied[k] = v
	}
	rt := &LiveRuntime{
		http:   NewHTTPClient(5 * time.Minute),
		keys:   copied,
		target: LiveTarget{Preset: preset, Model: model, Effort: effort},
		// Generous buffer: a fast stream emits a delta per token chunk and
		// send() drops rather than blocks when the channel fills.
		events:    make(chan Event, 1024),
		registry:  NewRunRegistry(),
		workspace: ws,
		retryBase: time.Second,
		usage:     map[string]int{},
		context:   map[string]int{},
		contexts:  map[string]int{},
	}
	/* MCP servers from mcp.json start in the background; their tools appear
	   in the next job once their handshake lands. */
	defaultMCP.Start(ws)
	defaultPlugins.Start(ws)
	return rt, nil
}

// SetSkills wires the app's skill store for the skill/skill_manage tools.
func (l *LiveRuntime) SetSkills(m SkillManager) { l.skills = m }

// SetCron wires the app's cron store/scheduler for the cronjob tool.
func (l *LiveRuntime) SetCron(c CronRunner) { l.cron = c }

// Usage implements Runtime: the estimated tokens a session has spent.
//
// The count is an estimate — roughly four characters to a token — because the
// providers do not always report usage, and a budget that only works when
// the provider is in a good mood is not a budget.
func (l *LiveRuntime) Usage(sessionID string) int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.usage[sessionID]
}

// addUsage records the tokens a request and its answer cost.
func (l *LiveRuntime) addUsage(sessionID string, sent, received int) {
	if sessionID == "" {
		return
	}
	est := (sent + received) / 4
	if est < 1 {
		est = 1
	}
	l.mu.Lock()
	l.usage[sessionID] += est
	l.mu.Unlock()
}

// SetCompression adopts the operator's auto-compression policy.
func (l *LiveRuntime) SetCompression(c CompressionSettings) {
	l.mu.Lock()
	l.compression = c
	l.mu.Unlock()
}

// Compression returns the current policy.
func (l *LiveRuntime) Compression() CompressionSettings {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.compression
}

// setContext records the estimated size of the request that just ran.
func (l *LiveRuntime) setContext(sessionID string, tokens int) {
	if sessionID == "" {
		return
	}
	if tokens < 0 {
		tokens = 0
	}
	l.mu.Lock()
	l.context[sessionID] = tokens
	l.mu.Unlock()
}

// ContextUsed is the estimated tokens in the session's live window.
func (l *LiveRuntime) ContextUsed(sessionID string) int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.context[sessionID]
}

// ContextLimit is the model's context window, in tokens. A window the
// provider reported for this exact model wins over the id-based estimate:
// OpenRouter publishes 1M for models whose family name would otherwise look
// like a 128k one.
func (l *LiveRuntime) ContextLimit() int {
	l.mu.RLock()
	t := l.target
	reported := l.contexts[modelKey(t.Preset, t.Model)]
	l.mu.RUnlock()
	if reported > 0 {
		return reported
	}
	return ContextWindowFor(t.Model)
}

// SetContextWindows records context windows the provider reported. The map is
// keyed by provider/model, is copied, and is merged so a later fetch for one
// provider cannot erase the windows learned for another.
func (l *LiveRuntime) SetContextWindows(contexts map[string]int) {
	if len(contexts) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.contexts == nil {
		l.contexts = map[string]int{}
	}
	for k, v := range contexts {
		if v > 0 {
			l.contexts[k] = v
		}
	}
}

// SetModelEfforts records effort levels a provider reported for its models.
// The map is keyed by provider/model, is copied, and is merged so a later
// fetch for one provider cannot erase levels learned for another.
func (l *LiveRuntime) SetModelEfforts(efforts map[string][]Effort) {
	if len(efforts) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.modelEfforts == nil {
		l.modelEfforts = map[string][]Effort{}
	}
	for k, v := range efforts {
		if len(v) > 0 {
			l.modelEfforts[k] = append([]Effort(nil), v...)
		}
	}
}

// ModelEfforts returns the effort levels reported for a provider/model, or
// nil when the provider reported none (unknown = every level offered).
func (l *LiveRuntime) ModelEfforts(p ProviderID, model string) []Effort {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return append([]Effort(nil), l.modelEfforts[modelKey(p, model)]...)
}

// modelKey is the provider-qualified model id used for window metadata. The
// same id can mean different things on different providers.
func modelKey(p ProviderID, model string) string {
	return string(p) + "/" + model
}

// compressionDue reports whether the session is close enough to the limit that
// older turns should be dropped before the next request.
//
// The reserve depends on the window: the operator's token floor is the rule
// for large windows, 8% under 199k, and 5% under 128k. The smaller percentages
// are deliberately not raised to the floor: on a 100k window a 10k floor would
// fire before the 5% rule and make the small-window setting meaningless.
func (l *LiveRuntime) compressionDue(used, limit int) bool {
	c := l.Compression()
	if !c.Auto || limit <= 0 || used <= 0 {
		return false
	}
	reserve := c.Floor
	switch {
	case limit < 128_000:
		reserve = limit * c.PctSmall / 100
	case limit < 199_000:
		reserve = limit * c.PctMid / 100
	}
	if reserve <= 0 {
		reserve = c.Floor
	}
	if reserve <= 0 {
		return false
	}
	return limit-used <= reserve
}

// ContextWindowFor estimates a model's context window from its id. Providers
// do not report this consistently, so the table is deliberately conservative:
// guessing low only compresses earlier, guessing high overflows the provider.
func ContextWindowFor(model string) int {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case m == "":
		return 128_000
	case strings.Contains(m, "gemini"):
		return 1_000_000
	case strings.Contains(m, "ernie"):
		// Baidu's current preview models advertise a 1,024,000-token window.
		return 1_024_000
	case strings.Contains(m, "claude"):
		return 200_000
	case strings.Contains(m, "gpt-5"):
		// GPT-5 family on Console advertises a 272k window.
		return 272_000
	case strings.Contains(m, "gpt-4.1"):
		return 1_000_000
	case strings.Contains(m, "gpt-6"):
		return 272_000
	case strings.Contains(m, "gpt-4o"), strings.Contains(m, "gpt-4-turbo"):
		return 128_000
	case strings.Contains(m, "gpt-4"):
		return 128_000
	case strings.Contains(m, "gpt-3.5"):
		return 16_385
	case strings.Contains(m, "o1"), strings.Contains(m, "o3"), strings.Contains(m, "o4"):
		return 200_000
	case strings.Contains(m, "qwen"):
		return 131_072
	case strings.Contains(m, "grok"), strings.Contains(m, "kimi"),
		strings.Contains(m, "glm"), strings.Contains(m, "minimax"):
		// Console's 200k-class models. Deliberately conservative: the vendor
		// numbers vary, and compressing a little early is safe.
		return 200_000
	case strings.Contains(m, "deepseek"), strings.Contains(m, "llama"),
		strings.Contains(m, "mistral"), strings.Contains(m, "mixtral"),
		strings.Contains(m, "phi"):
		return 128_000
	}
	return 128_000
}

// Subscribe implements Runtime.
func (l *LiveRuntime) Subscribe() <-chan Event { return l.events }

// Label implements Runtime.
func (l *LiveRuntime) Label() string {
	t := l.Target()
	return fmt.Sprintf("%s:%s", t.Preset.Label(), t.Model)
}

// Workspace implements Runtime.
func (l *LiveRuntime) Workspace() string {
	if l.workspace == nil {
		return ""
	}
	return l.workspace.Root()
}

// Target returns a copy of the current target.
func (l *LiveRuntime) Target() LiveTarget {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.target
}

// SetTarget retargets a live runtime. Fails if the provider needs a key we do
// not have.
func (l *LiveRuntime) SetTarget(preset ProviderID, model string) error {
	if preset == Offline {
		return errors.New("offline is not a live provider")
	}
	l.mu.RLock()
	hasKey := l.keys[preset] != ""
	l.mu.RUnlock()
	if preset.NeedsKey() && !hasKey {
		return fmt.Errorf("no key for %s", preset.Label())
	}
	if strings.TrimSpace(model) == "" {
		model = preset.DefaultModel()
	}
	l.mu.Lock()
	l.target = LiveTarget{Preset: preset, Model: model, Effort: l.target.Effort}
	l.mu.Unlock()
	return nil
}

// SetEffort updates the reasoning effort.
func (l *LiveRuntime) SetEffort(e Effort) {
	l.mu.Lock()
	l.target.Effort = e
	l.mu.Unlock()
}

// RefreshKeys replaces the key map with a fresh snapshot (e.g. after
// /connect saved a new key). Without this, switching providers reuses the
// stale map from construction and the new provider looks keyless.
func (l *LiveRuntime) RefreshKeys(keys map[ProviderID]string) {
	copied := make(map[ProviderID]string, len(keys))
	for k, v := range keys {
		copied[k] = v
	}
	l.mu.Lock()
	l.keys = copied
	l.mu.Unlock()
}

// Close implements Runtime.
func (l *LiveRuntime) Close() {
	l.registry.CancelAll()
	defaultMCP.StopAll()
	defaultPlugins.StopAll()
	if l.workspace != nil {
		l.workspace.CloseBrowser()
		l.workspace.CloseLSP()
	}
}

// baseURL honours MECH_BASE_URL for OpenAI-compatible presets, which is how a
// self-hosted gateway or proxy is pointed at.
func baseURLFor(preset ProviderID) string {
	if preset.Protocol() == ProtoOpenAI {
		if u := strings.TrimSpace(os.Getenv("MECH_BASE_URL")); u != "" {
			return u
		}
	}
	return preset.BaseURL()
}

func (l *LiveRuntime) send(e Event) {
	select {
	case l.events <- e:
	default: // never block the run on a slow reader
	}
}

func isCancelled(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// CancelRun implements Runtime.
func (l *LiveRuntime) CancelRun(sessionID, taskID string) error {
	return l.registry.Cancel(sessionID, taskID)
}

// Approve implements Runtime.
func (l *LiveRuntime) Approve(callID string) error {
	l.registry.Decide(callID, approved, "")
	return nil
}

// Deny implements Runtime.
func (l *LiveRuntime) Deny(callID, reason string) error {
	l.registry.Decide(callID, denied, reason)
	return nil
}

// Answer implements Runtime: the operator's reply to a question.
func (l *LiveRuntime) Answer(callID, text string) error {
	l.registry.Decide(callID, answered, text)
	return nil
}

// StartRun implements Runtime.
func (l *LiveRuntime) StartRun(sessionID, prompt string, mode Mode, history []Turn, opts ...RunOption) (string, error) {
	t := l.Target()
	// A 429 just told us to slow down. Another request now would be the exact
	// hammering that turns a short limit into a wall of 429s.
	if left, why := l.cooldown(); left > 0 {
		msg := fmt.Sprintf("%s is rate limiting this key (HTTP 429) — try again in %s",
			t.Preset.Label(), waitLabel(left))
		if why != "" {
			msg += ": " + why
		}
		return "", errors.New(msg)
	}
	taskID := NewID()
	cancelled, err := l.registry.Register(sessionID, taskID)
	if err != nil {
		return "", err
	}
	var images []ChatImage
	for _, opt := range opts {
		images = append(images, opt.Images...)
	}

	go l.run(sessionID, taskID, prompt, mode, history, images, t, cancelled)
	return taskID, nil
}

// maybeCompress compacts an over-budget run on whole tool rounds, preserving
// the original operator request and a digest of what was removed. Tool-call and
// tool-result messages are never split apart, so the next request stays valid
// for OpenAI, Anthropic and Gemini. It reports what it did in the transcript
// so a silently shortened conversation is impossible.
func (l *LiveRuntime) maybeCompress(sessionID, taskID string, preset ProviderID, history []Turn, followups []any, roundStarts []int) ([]Turn, []any, []int) {
	limit := l.ContextLimit()
	used := l.ContextUsed(sessionID)
	if !l.compressionDue(used, limit) {
		return history, followups, roundStarts
	}
	bounds := append(append([]int{}, roundStarts...), len(followups))
	res := compactContext(preset, limit, used, history, followups, bounds)
	if res.droppedTurns == 0 && res.droppedRounds == 0 {
		return history, followups, roundStarts
	}
	// Reflect the smaller window immediately so the meter and the next check
	// do not keep compressing the same run.
	l.setContext(sessionID, used/2)
	l.send(Event{
		Kind: EvRunNotice, SessionID: sessionID, TaskID: taskID,
		Text: fmt.Sprintf("Context was %d of %d tokens — summarized %d older turn(s) and %d tool round(s) to keep the run inside the window",
			used, limit, res.droppedTurns, res.droppedRounds),
	})
	return res.history, res.followups, res.roundStarts
}

// run is the agent loop: request -> (tool call? approve, execute, feed back)
// -> repeat. Capped at MaxToolRounds.
func (l *LiveRuntime) run(sessionID, taskID, prompt string, mode Mode, history []Turn, images []ChatImage, t LiveTarget, cancelled chan struct{}) {
	defer l.registry.Finish(sessionID, taskID)
	// A provider reply is untrusted input and a runtime bug must not kill the
	// window mid-run. Report it as a failed run instead of crashing the app.
	defer func() {
		if r := recover(); r != nil {
			l.send(Event{Kind: EvRunFailed, SessionID: sessionID, TaskID: taskID,
				Text: fmt.Sprintf("internal error during the run: %v", r)})
		}
	}()

	l.send(Event{Kind: EvRunStarted, SessionID: sessionID, TaskID: taskID})
	/* Ensure MCP servers are up (a previous runtime's Close may have
	   stopped them); a running set for this workspace is a no-op. */
	defaultMCP.Start(l.workspace)
	defaultPlugins.Start(l.workspace)

	var followups []any
	var roundStarts []int
	guard := newProgressGuard()
	outcome := OutcomePlan
	if mode == ModeAsk {
		outcome = OutcomeAsk
	}
	// The verification gate tracks what this run changed and what the last
	// check said, so a build run cannot report done on broken code silently.
	verifyRounds := 0
	var changed []string
	seenPath := map[string]bool{}
	lastCheck := ""
	checksFailing := false

	for round := 0; round <= MaxToolRounds; round++ {
		if isCancelled(cancelled) {
			l.send(Event{Kind: EvRunFailed, SessionID: sessionID, TaskID: taskID, Text: "run cancelled"})
			return
		}
		history, followups, roundStarts = l.maybeCompress(sessionID, taskID, t.Preset, history, followups, roundStarts)
		var roundImages []ChatImage
		if round == 0 {
			// The first request carries the pictures. Later rounds already
			// have the user turn in their followups; resending the bytes
			// would multiply the bill without adding context.
			roundImages = images
		}
		job := BuildJobWithImages(t.Preset, baseURLFor(t.Preset), t.Model, t.Effort, mode, prompt, history, followups, roundImages)
		// Streamed fragments go straight to the transcript as they land;
		// `streamed` then says the accumulated text must not be re-sent. The
		// reasoning trace streams on its own channel so it can never be
		// mistaken for the answer.
		reply, err := l.postWithRetryStream(sessionID, taskID, job, t.Preset, cancelled, func(s string) {
			l.send(Event{Kind: EvAssistantDelta, SessionID: sessionID, TaskID: taskID, Text: s})
		}, func(s string) {
			l.send(Event{Kind: EvReasoningDelta, SessionID: sessionID, TaskID: taskID, Text: s})
		})
		if err != nil {
			if isCancelled(cancelled) {
				l.send(Event{Kind: EvRunFailed, SessionID: sessionID, TaskID: taskID, Text: "run cancelled"})
				return
			}
			l.send(Event{Kind: EvRunFailed, SessionID: sessionID, TaskID: taskID, Text: err.Error()})
			return
		}
		text, calls := reply.text, reply.calls
		if reply.reasoning != "" && !reply.reasoningStreamed {
			l.send(Event{Kind: EvReasoningDelta, SessionID: sessionID, TaskID: taskID, Text: reply.reasoning})
		}
		if text != "" && !reply.streamed {
			l.send(Event{Kind: EvAssistantDelta, SessionID: sessionID, TaskID: taskID, Text: text})
		}

		if len(calls) == 0 {
			// Verification gate: a build run that changed files does not get
			// to call itself finished until the project's own checks pass.
			// Failures go back to the model as a follow-up turn, bounded by
			// MaxVerifyRounds and by the remaining tool-round budget.
			if mode == ModeBuild && len(changed) > 0 && verifyRounds < MaxVerifyRounds && round < MaxToolRounds {
				report := lastCheck
				if report == "" {
					l.send(Event{Kind: EvRunNotice, SessionID: sessionID, TaskID: taskID,
						Text: "Verifying the change with the project's checks"})
					if l.workspace == nil {
						report = "No diagnostics available here: no workspace is open."
					} else if r, derr := l.workspace.Diagnostics(""); derr != nil {
						report = "Error: " + derr.Error()
					} else {
						report = r
					}
					if isCancelled(cancelled) {
						l.send(Event{Kind: EvRunFailed, SessionID: sessionID, TaskID: taskID, Text: "run cancelled"})
						return
					}
				}
				if diagnosticsFailed(report) {
					checksFailing = true
					if !mentionsChangedFile(report, changed) {
						l.send(Event{Kind: EvRunNotice, SessionID: sessionID, TaskID: taskID,
							Text: "Project checks report failures outside the files this run changed; leaving them alone"})
					} else {
						verifyRounds++
						l.send(Event{Kind: EvRunNotice, SessionID: sessionID, TaskID: taskID,
							Text: fmt.Sprintf("Project checks failed; sending the output back to the model to fix (%d of %d)",
								verifyRounds, MaxVerifyRounds)})
						followups = append(followups, verificationFollowup(t.Preset, report))
						continue
					}
				} else if !strings.Contains(report, "No diagnostics available") {
					checksFailing = false
					l.send(Event{Kind: EvRunNotice, SessionID: sessionID, TaskID: taskID,
						Text: "Project checks passed"})
				}
			}
			// Never overwrite a denial: the model wrapping up normally after a
			// rejected call is still a denied run, not a clean completion.
			if mode == ModeBuild && outcome != OutcomeDenied {
				outcome = OutcomeComplete
			}
			break
		}
		if round == MaxToolRounds {
			l.send(Event{
				Kind: EvAssistantDelta, SessionID: sessionID, TaskID: taskID,
				Text: fmt.Sprintf("(stopped after %d tool rounds — send another prompt to continue)", MaxToolRounds),
			})
			if mode == ModeBuild && outcome != OutcomeDenied {
				outcome = OutcomeComplete
			}
			break
		}

		// Echo the assistant turn, then run each requested tool.
		roundStarts = append(roundStarts, len(followups))
		followups = append(followups, toolFollowups(t.Preset, text, calls)...)
		if warn := guard.round(calls); warn != "" {
			l.send(Event{Kind: EvRunNotice, SessionID: sessionID, TaskID: taskID, Text: warn})
			followups = append(followups, noticeMessage(t.Preset, warn))
		}
		for _, call := range calls {
			if isCancelled(cancelled) {
				l.send(Event{Kind: EvRunFailed, SessionID: sessionID, TaskID: taskID, Text: "run cancelled"})
				return
			}
			/* Plugin beforeTool hooks run before the approval prompt, so a
			   rewrite is what the operator sees and approves. A deny is
			   reported like an operator denial, with the plugin's reason. */
			if deny, why := defaultPlugins.BeforeTool(&call); deny {
				denyID := NewID()
				summary := "denied by plugin"
				if why != "" {
					summary += ": " + why
				}
				l.send(Event{Kind: EvToolProposed, SessionID: sessionID, TaskID: taskID, CallID: denyID, Tool: call.Name, Summary: summary})
				l.send(Event{Kind: EvToolFinished, SessionID: sessionID, TaskID: taskID, CallID: denyID, Summary: summary, Success: false})
				followups = appendToolResult(followups, t.Preset, call,
					"A plugin denied this tool call ("+why+"). Do not retry it; continue without it or ask what to do instead.")
				outcome = OutcomeDenied
				if mode != ModeBuild {
					outcome = OutcomeAsk
				}
				continue
			}
			call = normalizeToolCall(call)
			reason := DescribeTool(call)
			callID := NewID()
			l.send(Event{Kind: EvToolProposed, SessionID: sessionID, TaskID: taskID, CallID: callID, Tool: call.Name, Summary: reason})
			l.send(Event{Kind: EvApprovalRequired, SessionID: sessionID, TaskID: taskID, CallID: callID, Tool: call.Name, Reason: reason, Args: stringArgs(call)})

			res, ok := l.registry.awaitApproval(l.registry.AskApproval(callID), cancelled, ApprovalTimeout)
			if !ok {
				// Cancelled or timed out: end the run so the session does
				// not stay busy. A timeout is a failure, a cancel is a
				// cancel — neither is a plain denial to continue from.
				if isCancelled(cancelled) {
					l.send(Event{Kind: EvToolFinished, SessionID: sessionID, TaskID: taskID, CallID: callID, Summary: "run cancelled; tool not executed", Success: false})
					l.send(Event{Kind: EvRunFailed, SessionID: sessionID, TaskID: taskID, Text: "run cancelled"})
				} else {
					l.send(Event{Kind: EvToolFinished, SessionID: sessionID, TaskID: taskID, CallID: callID, Summary: "approval timed out; tool not executed", Success: false})
					followups = appendToolResult(followups, t.Preset, call,
						"The approval timed out. Do not retry it; continue without it or ask what to do instead.")
					outcome = OutcomeDenied
					if mode != ModeBuild {
						outcome = OutcomeAsk
					}
					continue
				}
				return
			}
			if res.decision != approved {
				summary := "denied: " + res.reason
				if res.reason == "" {
					summary = "denied by approver; tool not executed"
				}
				l.send(Event{Kind: EvToolFinished, SessionID: sessionID, TaskID: taskID, CallID: callID, Summary: summary, Success: false})
				followups = appendToolResult(followups, t.Preset, call,
					"The operator denied this tool call. Do not retry it; continue without it or ask what to do instead.")
				if res.decision == denied {
					outcome = OutcomeDenied
					if mode != ModeBuild {
						outcome = OutcomeAsk
					}
				}
				continue
			}

			if warn, blocked := guard.before(call); blocked {
				l.send(Event{Kind: EvToolFinished, SessionID: sessionID, TaskID: taskID, CallID: callID, Tool: call.Name, Summary: "blocked: repeated identical call", Success: false})
				followups = appendToolResult(followups, t.Preset, call, warn)
				continue
			}
			l.send(Event{Kind: EvToolStarted, SessionID: sessionID, TaskID: taskID, CallID: callID, Tool: call.Name})
			out := l.executeTool(sessionID, taskID, call, cancelled)
			out = defaultPlugins.AfterTool(call, out)
			if warn, stop := guard.after(out.Success); stop {
				l.send(Event{Kind: EvRunNotice, SessionID: sessionID, TaskID: taskID, Text: warn})
				l.send(Event{Kind: EvRunFailed, SessionID: sessionID, TaskID: taskID, Text: warn})
				return
			} else if warn != "" {
				out.Detail = strings.TrimRight(out.Detail, "\n") + "\n\n" + warn
			}
			if out.Success {
				if mutatesWorkspace(call) {
					for _, p := range changedPaths(call) {
						if p != "" && !seenPath[p] {
							seenPath[p] = true
							changed = append(changed, p)
						}
					}
					// Any edit makes an earlier check stale.
					lastCheck = ""
				}
				if call.Name == "diagnostics" && len(changed) > 0 {
					lastCheck = out.Detail
				}
			} else if hint := toolHint(call, out.Detail); hint != "" && !strings.Contains(out.Detail, hint) {
				out.Detail = strings.TrimRight(out.Detail, "\n") + "\n" + hint
			}
			l.send(Event{Kind: EvToolOutput, SessionID: sessionID, TaskID: taskID, CallID: callID, Tool: call.Name, Text: out.Detail})
			l.send(Event{Kind: EvToolFinished, SessionID: sessionID, TaskID: taskID, CallID: callID, Tool: call.Name, Summary: out.Summary, Success: out.Success})
			followups = appendToolResult(followups, t.Preset, call, out.Detail)
		}
	}

	if checksFailing {
		l.send(Event{Kind: EvRunNotice, SessionID: sessionID, TaskID: taskID,
			Text: "Run ended with project checks still failing; the failures were not fixed"})
	}
	l.send(Event{Kind: EvRunFinished, SessionID: sessionID, TaskID: taskID, Outcome: string(outcome)})
}

// chatResult is one parsed provider reply: the visible answer, the model's
// reasoning trace (when the provider exposed one), and any tool calls.
// streamed says the text was already forwarded to onDelta; reasoningStreamed
// says the same for onReasoning, so callers do not send either twice.
type chatResult struct {
	text              string
	reasoning         string
	calls             []ToolCall
	streamed          bool
	reasoningStreamed bool
}

// post issues one chat request and parses the reply. For a streaming
// OpenAI-compatible job, text fragments are forwarded to onDelta and reasoning
// fragments to onReasoning as they arrive.
func (l *LiveRuntime) post(job ChatJob, preset ProviderID, onDelta, onReasoning func(string)) (chatResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	body, err := json.Marshal(job.Body)
	if err != nil {
		return chatResult{}, fmt.Errorf("could not encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, job.URL, bytes.NewReader(body))
	if err != nil {
		return chatResult{}, fmt.Errorf("bad request url: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range job.Headers {
		req.Header.Set(k, v)
	}
	l.mu.RLock()
	key := l.keys[preset]
	l.mu.RUnlock()
	if key != "" {
		switch preset.Protocol() {
		case ProtoAnthropic:
			req.Header.Set("x-api-key", key)
		case ProtoGemini:
			// Gemini's API carries the key as a query param.
			q := req.URL.Query()
			q.Set("key", key)
			req.URL.RawQuery = q.Encode()
		default:
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}

	resp, err := l.http.Do(req)
	if err != nil {
		// Never echo the URL: for Gemini it contains the key. *url.Error wraps
		// the cause and formats the URL, so unwrap before it reaches the UI.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return chatResult{}, &apiError{provider: preset, message: err.Error(), network: true}
	}
	defer resp.Body.Close()
	l.captureRate(resp.Header)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		return chatResult{}, &apiError{
			provider:   preset,
			status:     resp.StatusCode,
			message:    providerMessage(raw),
			retryAfter: retryAfter(resp.Header),
		}
	}
	if job.Stream {
		return l.postStream(resp, preset, onDelta, onReasoning)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return chatResult{}, fmt.Errorf("%s returned an unreadable body", preset.Label())
	}
	text, reasoning, calls, ok := parseReplyFull(preset, raw)
	if !ok {
		// Some providers answer 200 with an error object when the chosen model
		// cannot be reached. That sentence is the only useful part.
		if msg := providerMessage(raw); msg != "" {
			return chatResult{}, &apiError{provider: preset, message: msg}
		}
		// Otherwise the body held no content and no error sentence: a short
		// excerpt says why, instead of a bare "no usable content".
		return chatResult{}, &apiError{provider: preset, message: "no usable content in the reply: " + bodySnippet(raw), empty: true}
	}
	return chatResult{text: text, reasoning: reasoning, calls: calls}, nil
}

// postStream consumes one SSE reply, forwarding text fragments to onDelta and
// reasoning fragments to onReasoning as they arrive. A provider that ignores
// stream:true and answers plain JSON falls back to the buffered parse. A
// stream that dies after text already reached the transcript is a partial
// error: retrying it would print the answer twice.
func (l *LiveRuntime) postStream(resp *http.Response, preset ProviderID, onDelta, onReasoning func(string)) (chatResult, error) {
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 4<<20)
	var acc streamReader
	switch preset.Protocol() {
	case ProtoAnthropic:
		acc = &anthropicStream{}
	case ProtoGemini:
		acc = &geminiStream{}
	default:
		acc = &streamAccum{tools: map[int]*streamToolAccum{}}
	}
	var fallback strings.Builder
	sawData, sawDone := false, false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue // blank separator or SSE comment (e.g. OpenRouter keepalives)
		}
		if strings.HasPrefix(line, "event:") || strings.HasPrefix(line, "id:") || strings.HasPrefix(line, "retry:") {
			continue // SSE metadata; Anthropic repeats the event name in data.type
		}
		if strings.HasPrefix(line, "data:") {
			sawData = true
			payload := strings.TrimSpace(line[len("data:"):])
			if payload == "[DONE]" {
				sawDone = true
				break
			}
			acc.feed(payload, onDelta, onReasoning)
			continue
		}
		fallback.WriteString(line)
	}
	// Flush the DSML filter's held-back tail so the returned text matches
	// what was streamed to the transcript.
	acc.finish(onDelta)
	if msg := acc.errMessage(); msg != "" {
		return chatResult{}, &apiError{provider: preset, message: msg, partial: acc.chunkCount() > 0}
	}
	if scanErr := scanner.Err(); scanErr != nil && sawData && acc.chunkCount() > 0 {
		return chatResult{}, &apiError{provider: preset, message: "stream interrupted: " + scanErr.Error(), partial: true}
	}
	if !sawData {
		raw := []byte(fallback.String())
		text, reasoning, calls, ok := parseReplyFull(preset, raw)
		if !ok {
			if msg := providerMessage(raw); msg != "" {
				return chatResult{}, &apiError{provider: preset, message: msg}
			}
			return chatResult{}, &apiError{provider: preset, message: "no usable content in the reply: " + bodySnippet(raw), empty: true}
		}
		return chatResult{text: text, reasoning: reasoning, calls: calls}, nil
	}
	if !sawDone && !acc.done() && acc.chunkCount() > 0 {
		return chatResult{}, &apiError{provider: preset, message: "stream ended before completion", partial: true}
	}
	text, reasoning, calls := acc.result()
	if text == "" && len(calls) == 0 {
		return chatResult{}, &apiError{provider: preset, message: "no usable content in the reply", empty: true}
	}
	return chatResult{
		text:              text,
		reasoning:         reasoning,
		calls:             calls,
		streamed:          true,
		reasoningStreamed: onReasoning != nil && reasoning != "",
	}, nil
}

// bodySnippet is a short, single-line excerpt of a provider body, for the
// error message when the reply held nothing usable.
func bodySnippet(raw []byte) string {
	s := strings.Join(strings.Fields(string(raw)), " ")
	return clipMessage(s)
}

// affordableTokens reads the answer budget a provider says it can pay for.
// OpenRouter answers a low balance with "you requested up to 2000 tokens, but
// can only afford 222" — asking for 222 instead turns a hard failure into a
// working request.
func affordableTokens(msg string) int {
	const marker = "can only afford "
	i := strings.Index(msg, marker)
	if i < 0 {
		return 0
	}
	rest := msg[i+len(marker):]
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0
	}
	n, err := strconv.Atoi(rest[:end])
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// errCancelled ends a retry loop when the operator stopped the run.
var errCancelled = errors.New("run cancelled")

// postWithRetry sends one chat request, retrying only the failures that can
// pass: a transport error, a 429, or a 5xx. A Retry-After longer than
// maxRetryWait is not slept through — the run fails with the provider's own
// sentence instead of hanging on a daily limit that will not clear.
//
// A low balance is handled here too: the provider says how many tokens it can
// afford, and the request is re-issued asking for exactly that. The same
// happens when a reply comes back empty, which is what a cut-short answer
// looks like.
func (l *LiveRuntime) postWithRetry(sessionID, taskID string, job ChatJob, preset ProviderID, cancelled <-chan struct{}) (string, []ToolCall, error) {
	text, calls, _, err := l.postWithRetryDelta(sessionID, taskID, job, preset, cancelled, nil)
	return text, calls, err
}

// postWithRetryDelta is postWithRetry with live text forwarding: onDelta
// receives each streamed fragment as it lands, and the returned streamed
// flag says the text already went out (callers must not send it again). The
// reasoning trace is discarded; the run path uses postWithRetryStream so it
// can show it live.
// retryDelay is the wait before the next try within one request: the
// attempt-th rung of 1s, 2s, 4s, 8s, 16s (×base), then +1s steps — 17s,
// 18s, 19s… — instead of doubling forever into minutes of dead air.
func retryDelay(attempt int, base time.Duration) time.Duration {
	if base <= 0 {
		base = time.Second
	}
	if attempt < 1 {
		attempt = 1
	}
	if attempt <= 5 {
		return time.Duration(1<<uint(attempt-1)) * base
	}
	return time.Duration(16+(attempt-5)) * base
}

func (l *LiveRuntime) postWithRetryDelta(sessionID, taskID string, job ChatJob, preset ProviderID, cancelled <-chan struct{}, onDelta func(string)) (string, []ToolCall, bool, error) {
	reply, err := l.postWithRetryStream(sessionID, taskID, job, preset, cancelled, onDelta, nil)
	return reply.text, reply.calls, reply.streamed, err
}

// postWithRetryStream is postWithRetry with live forwarding: onDelta receives
// each streamed text fragment and onReasoning each reasoning fragment as it
// lands. The returned reply says which parts already went out, so callers do
// not send them twice.
func (l *LiveRuntime) postWithRetryStream(sessionID, taskID string, job ChatJob, preset ProviderID, cancelled <-chan struct{}, onDelta, onReasoning func(string)) (chatResult, error) {
	job = l.cappedJob(job)
	shrinks := 0
	waits := 0
	for attempt := 1; ; attempt++ {
		reply, err := l.post(job, preset, onDelta, onReasoning)
		if err == nil {
			sent := requestSize(job)
			l.addUsage(sessionID, sent, len(reply.text))
			l.setContext(sessionID, (sent+len(reply.text))/4)
			return reply, nil
		}

		var ae *apiError
		isAPI := errors.As(err, &ae)

		// The balance cannot cover the answer we asked for. Ask for what it
		// can cover instead of failing the run.
		if isAPI && ae.status == http.StatusPaymentRequired {
			if n := affordableTokens(ae.message); n > 0 && shrinks < 2 {
				shrinks++
				l.setOutputCap(n)
				job = capMaxTokens(job, n)
				l.send(Event{
					Kind: EvRunNotice, SessionID: sessionID, TaskID: taskID,
					Text: fmt.Sprintf("%s can afford %d tokens — asking for that instead", preset.Label(), n),
				})
				continue
			}
			// Otherwise the provider is saying a request of ours is still in
			// flight and the balance only allows one at a time. Wait for it
			// to settle and try again.
			if waits < 2 {
				waits++
				l.send(Event{
					Kind: EvRunNotice, SessionID: sessionID, TaskID: taskID,
					Text: fmt.Sprintf("%s is busy with an earlier request — retrying in %s",
						preset.Label(), waitLabel(creditWait)),
				})
				if !sleepOrStop(cancelled, creditWait) {
					return chatResult{}, errCancelled
				}
				continue
			}
		}

		// A reply that arrived with nothing in it: the answer was cut short.
		// Halve the budget and ask again, once.
		if isAPI && ae.empty && shrinks < 2 {
			shrinks++
			n := l.currentCap()
			if n <= 0 {
				n = defaultMaxTokens
			}
			n = n / 2
			if n < minMaxTokens {
				n = minMaxTokens
			}
			l.setOutputCap(n)
			job = capMaxTokens(job, n)
			l.send(Event{
				Kind: EvRunNotice, SessionID: sessionID, TaskID: taskID,
				Text: fmt.Sprintf("the provider returned an empty answer — asking for %d tokens instead", n),
			})
			continue
		}

		retryable := isAPI && ae.retryable()
		limit := maxAttempts
		wait := time.Duration(0)
		if retryable {
			wait = ae.retryAfter
			if ae.status == http.StatusTooManyRequests {
				limit = maxRateLimitAttempts
				if wait > maxRateLimitWait {
					// The provider named a pause this run will not hold; the
					// reset time is more useful than another request.
					l.block(wait, ae.message)
					return chatResult{}, fmt.Errorf("%w (the provider asked for a %s pause)", err, waitLabel(wait))
				}
			}
			if wait <= 0 {
				wait = retryDelay(attempt, l.retryBase)
			}
		}

		if !retryable || attempt >= limit {
			if isAPI && ae.status == http.StatusTooManyRequests {
				cool := ae.retryAfter
				if cool < minRateLimitCooldown {
					cool = minRateLimitCooldown
				}
				l.block(cool, ae.message)
			}
			return chatResult{}, err
		}
		/* The cap covers waits the provider asked for, not our own ladder:
		   sleeping through someone else's daily limit is a hang, sleeping
		   17s on our own ladder is the retry policy working as set. */
		if isAPI && ae.retryAfter > 0 && wait > maxRetryWait {
			return chatResult{}, fmt.Errorf("%w (the provider asked for a %s pause)", err, waitLabel(wait))
		}

		l.send(Event{
			Kind: EvRunNotice, SessionID: sessionID, TaskID: taskID,
			Text: fmt.Sprintf("%s — retrying in %s (attempt %d of %d)",
				err.Error(), waitLabel(wait), attempt+1, limit),
		})
		if !sleepOrStop(cancelled, wait) {
			return chatResult{}, errCancelled
		}
	}
}

// requestSize is a rough measure of how much a request sends, for the usage
// estimate.
func requestSize(job ChatJob) int {
	body, err := json.Marshal(job.Body)
	if err != nil {
		return 0
	}
	return len(body)
}

// currentCap is the answer budget the runtime has settled on, or 0.
func (l *LiveRuntime) currentCap() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.outputCap
}

// setOutputCap remembers the smallest budget that worked.
func (l *LiveRuntime) setOutputCap(n int) {
	l.mu.Lock()
	if n > 0 && (l.outputCap == 0 || n < l.outputCap) {
		l.outputCap = n
	}
	l.mu.Unlock()
}

// cappedJob lowers the request's answer budget to what the provider can pay
// for, if it has told us.
func (l *LiveRuntime) cappedJob(job ChatJob) ChatJob {
	cap := l.currentCap()
	if cap <= 0 {
		return job
	}
	return capMaxTokens(job, cap)
}

// waitLabel renders a pause for the transcript: whole seconds, never "0s".
func waitLabel(d time.Duration) string {
	if d < time.Second {
		return "1s"
	}
	return d.Round(time.Second).String()
}

// sleepOrStop waits, and reports false when the run was cancelled meanwhile.
func sleepOrStop(cancelled <-chan struct{}, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-cancelled:
		return false
	case <-t.C:
		return true
	}
}

// ToolOutcome is the result of running one tool.
type ToolOutcome struct {
	Success bool
	Summary string
	Detail  string
}

// MaxSubagentRounds caps the nested rounds a subagent may run. Every round is
// a provider request, so this is the subagent's own budget on the operator's
// quota.
const MaxSubagentRounds = 4

// MaxSubagentBytes clips the report a subagent hands back, so a chatty
// investigation cannot flood the main conversation.
const MaxSubagentBytes = 12000

// executeTool runs a tool against the sandbox. Blocking file IO runs inline;
// the run is already on its own goroutine.
func (l *LiveRuntime) executeTool(sessionID, taskID string, call ToolCall, cancelled <-chan struct{}) ToolOutcome {
	if l.workspace == nil {
		return ToolOutcome{false, "no workspace", "Error: no workspace is open"}
	}
	switch call.Name {
	case "subagent":
		return l.runSubagent(sessionID, taskID, call, cancelled)
	case "questionnaire":
		return l.askUser(sessionID, taskID, call, cancelled)
	case "skill":
		if l.skills == nil {
			return ToolOutcome{false, "skills unavailable", "Error: the skill tool needs the app's skill store"}
		}
		text, err := l.skills.SkillView(call.Arg("name"))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, "skill " + call.Arg("name"), text}
	case "skill_manage":
		if l.skills == nil {
			return ToolOutcome{false, "skills unavailable", "Error: the skill_manage tool needs the app's skill store"}
		}
		text, err := l.skills.SkillManage(call.Arg("action"), call.Arg("name"), call.Arg("mode"), call.Arg("prompt"), call.Arg("old_text"), call.Arg("new_text"))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, "skill_manage " + call.Arg("action"), text}
	case "cronjob":
		if l.cron == nil {
			return ToolOutcome{false, "cron unavailable", "Error: the cronjob tool needs the app's scheduler"}
		}
		text, err := l.cron.CronAction(call.Arg("action"), call.Arg("id"), call.Arg("name"), call.Arg("schedule"), call.Arg("prompt"), call.Arg("mode"))
		if err != nil {
			return failure(err)
		}
		return ToolOutcome{true, "cronjob " + call.Arg("action"), text}
	case "image_generate":
		return l.generateImage(call)
	case "text_to_speech":
		return l.synthesizeSpeech(call)
	}
	if IsMCPToolName(call.Name) {
		return defaultMCP.Call(call.Name, call.Arguments)
	}
	if IsPluginToolName(call.Name) {
		return defaultPlugins.Call(call.Name, call.Arguments)
	}
	return ExecuteTool(l.workspace, call)
}

// askUser asks the operator a question and waits for the answer.
//
// The question travels down the same gate an approval uses, so the window
// already knows how to show it and how to send the reply back. The agent is
// blocked until the operator answers or the run is stopped.
// parseQuestionCall resolves the questionnaire arguments in their shapes:
// plain text, text + options/header/multiple, or a JSON array string of
// {question, header, options, multiple} objects (the OpenCode form — the
// first entry's options win, later question texts are appended).
func parseQuestionCall(call ToolCall) (text, header string, options []QuestionOption, multiple bool) {
	text = strings.TrimSpace(call.Arg("questions"))
	if text == "" {
		text = strings.TrimSpace(call.Arg("question"))
	}
	header = strings.TrimSpace(call.Arg("header"))
	multiple = call.BoolArg("multiple", false)
	options = questionOptionsFrom(call.Arguments["options"])
	if strings.HasPrefix(text, "[") {
		var arr []struct {
			Question string            `json:"question"`
			Header   string            `json:"header"`
			Options  []json.RawMessage `json:"options"`
			Multiple bool              `json:"multiple"`
		}
		if err := json.Unmarshal([]byte(text), &arr); err == nil && len(arr) > 0 {
			if header == "" {
				header = arr[0].Header
			}
			if len(options) == 0 && len(arr[0].Options) > 0 {
				var list []any
				joined := []byte("[" + strings.Join(rawStrings(arr[0].Options), ",") + "]")
				if err := json.Unmarshal(joined, &list); err == nil {
					options = questionOptionsFrom(list)
				}
			}
			multiple = multiple || arr[0].Multiple
			var parts []string
			for _, e := range arr {
				if strings.TrimSpace(e.Question) != "" {
					parts = append(parts, strings.TrimSpace(e.Question))
				}
			}
			if len(parts) > 0 {
				text = strings.Join(parts, "\n")
			}
		}
	}
	return text, header, options, multiple
}

func rawStrings(raws []json.RawMessage) []string {
	out := make([]string, len(raws))
	for i, r := range raws {
		out[i] = string(r)
	}
	return out
}

// questionOptionsFrom converts an options argument (strings, or
// {label, description} objects, as decoded JSON) into QuestionOptions.
func questionOptionsFrom(v any) []QuestionOption {
	var out []QuestionOption
	add := func(label, desc string) {
		if strings.TrimSpace(label) == "" {
			return
		}
		out = append(out, QuestionOption{Label: strings.TrimSpace(label), Description: strings.TrimSpace(desc)})
	}
	switch t := v.(type) {
	case []any:
		for _, item := range t {
			switch o := item.(type) {
			case string:
				add(o, "")
			case map[string]any:
				label, _ := o["label"].(string)
				desc, _ := o["description"].(string)
				add(label, desc)
			}
		}
	case []string:
		for _, s := range t {
			add(s, "")
		}
	}
	return out
}

func (l *LiveRuntime) askUser(sessionID, taskID string, call ToolCall, cancelled <-chan struct{}) ToolOutcome {
	questions, header, options, multiple := parseQuestionCall(call)
	if questions == "" {
		return ToolOutcome{false, "no question to ask", "Error: the questionnaire tool needs a question"}
	}
	args := map[string]string{"questions": questions}
	if header != "" {
		args["header"] = header
	}
	if multiple {
		args["multiple"] = "true"
	}
	if len(options) > 0 {
		if b, err := json.Marshal(options); err == nil {
			args["options"] = string(b)
		}
	}
	callID := NewID()
	l.send(Event{Kind: EvApprovalRequired, SessionID: sessionID, TaskID: taskID, CallID: callID,
		Tool: "questionnaire", Reason: "the agent is asking you a question",
		Args: args})

	res, ok := l.registry.awaitApproval(l.registry.AskApproval(callID), cancelled, ApprovalTimeout)
	if !ok {
		if isCancelled(cancelled) {
			return ToolOutcome{false, "question cancelled", "Error: the run was cancelled while the question was open"}
		}
		return ToolOutcome{false, "question timed out", "Error: nobody answered the question in time"}
	}
	if res.decision != answered {
		return ToolOutcome{false, "question dismissed", "Error: the question was dismissed without an answer"}
	}
	answer := strings.TrimSpace(res.reason)
	if answer == "" {
		return ToolOutcome{false, "question not answered", "Error: the answer was empty"}
	}
	return ToolOutcome{true, "the operator answered", answer}
}

// runSubagent delegates an investigation to a nested provider loop.
//
// The operator approves the delegation once, in the normal approval gate; the
// subagent's own calls are not gated one by one. A read-only subagent may
// only look; a writing one may also change files, and the sandbox still
// bounds every path it touches.
//
// The kind decides the system prompt and the budget; the count runs several
// of them at once.
func (l *LiveRuntime) runSubagent(sessionID, taskID string, call ToolCall, cancelled <-chan struct{}) ToolOutcome {
	spec := subagentSpecFor(call.Arg("kind"))
	prompt := subagentPrompt(call)
	if prompt == "" {
		return ToolOutcome{false, "subagent needs a prompt", "Error: the subagent tool needs a prompt to investigate"}
	}
	write := subagentWrites(call)
	count := call.IntArg("count", 1)
	if count < 1 {
		count = 1
	}
	if count > MaxParallelSubagents {
		count = MaxParallelSubagents
	}

	switch spec.Kind {
	case kindVote:
		return l.runVote(sessionID, taskID, spec, prompt, count, cancelled)
	case kindTeams:
		return l.runTeams(sessionID, taskID, spec, prompt, count, cancelled)
	}

	if count > 1 {
		return l.runParallel(sessionID, taskID, spec, prompt, write, count, cancelled)
	}
	report, used, err := l.runOneSubagent(sessionID, taskID, spec, prompt, write, cancelled)
	if err != nil {
		return failure(err)
	}
	return ToolOutcome{true, fmt.Sprintf("%s reported back (%d tool calls)", spec.Label, used), report}
}

// MaxParallelSubagents is how many subagents may run at once. Each one is a
// provider request, so the count is a budget as much as a speed-up.
const MaxParallelSubagents = 4

// runParallel runs several subagents at once and hands back their reports.
func (l *LiveRuntime) runParallel(sessionID, taskID string, spec subagentSpec, prompt string, write bool, count int, cancelled <-chan struct{}) ToolOutcome {
	l.send(Event{Kind: EvRunNotice, SessionID: sessionID, TaskID: taskID,
		Text: fmt.Sprintf("Running %d %ss in parallel", count, spec.Label)})

	type result struct {
		report string
		used   int
		err    error
	}
	results := make([]result, count)
	done := make(chan int, count)
	for i := 0; i < count; i++ {
		go func(i int) {
			report, used, err := l.runOneSubagent(sessionID, taskID, spec, prompt, write, cancelled)
			results[i] = result{report, used, err}
			done <- i
		}(i)
	}
	for i := 0; i < count; i++ {
		<-done
	}
	var b strings.Builder
	used := 0
	for i, r := range results {
		if r.err != nil {
			fmt.Fprintf(&b, "--- %s %d failed: %v\n", spec.Label, i+1, r.err)
			continue
		}
		used += r.used
		fmt.Fprintf(&b, "--- %s %d ---\n%s\n", spec.Label, i+1, r.report)
	}
	return ToolOutcome{true, fmt.Sprintf("%d %ss reported back (%d tool calls)", count, spec.Label, used),
		strings.TrimRight(b.String(), "\n")}
}

// runVote asks several reviewers to pick the best candidate and reports the
// tally. The reviewers are asked to finish with "VERDICT: <n>"; a reviewer
// that does not is counted as undecided rather than guessed at.
func (l *LiveRuntime) runVote(sessionID, taskID string, spec subagentSpec, prompt string, count int, cancelled <-chan struct{}) ToolOutcome {
	if count < 2 {
		count = 2
	}
	if count > MaxParallelSubagents {
		count = MaxParallelSubagents
	}
	l.send(Event{Kind: EvRunNotice, SessionID: sessionID, TaskID: taskID,
		Text: fmt.Sprintf("Asking %d %ss to vote", count, spec.Label)})

	tally := map[int]int{}
	reports := make([]string, 0, count)
	for i := 0; i < count; i++ {
		report, _, err := l.runOneSubagent(sessionID, taskID, spec, prompt, false, cancelled)
		if err != nil {
			reports = append(reports, fmt.Sprintf("--- reviewer %d failed: %v", i+1, err))
			continue
		}
		reports = append(reports, fmt.Sprintf("--- reviewer %d ---\n%s", i+1, report))
		if v, ok := parseVerdict(report); ok {
			tally[v]++
		}
	}
	var b strings.Builder
	b.WriteString(strings.Join(reports, "\n"))
	b.WriteString("\n\nThe vote:\n")
	if len(tally) == 0 {
		b.WriteString("  nobody returned a verdict")
	} else {
		best, most := 0, 0
		for v, n := range tally {
			if n > most || (n == most && v < best) {
				best, most = v, n
			}
		}
		for v := 1; v <= 20; v++ {
			if n, ok := tally[v]; ok {
				fmt.Fprintf(&b, "  candidate %d: %d vote(s)\n", v, n)
			}
		}
		fmt.Fprintf(&b, "  winner: candidate %d with %d vote(s)\n", best, most)
	}
	return ToolOutcome{true, fmt.Sprintf("%d %ss voted", count, spec.Label), strings.TrimRight(b.String(), "\n")}
}

// parseVerdict reads the "VERDICT: <n>" line a reviewer ends with.
func parseVerdict(report string) (int, bool) {
	for _, line := range strings.Split(report, "\n") {
		line = strings.TrimSpace(line)
		upper := strings.ToUpper(line)
		if !strings.HasPrefix(upper, "VERDICT:") {
			continue
		}
		rest := strings.TrimSpace(upper[len("VERDICT:"):])
		n := 0
		for _, r := range rest {
			if r < '0' || r > '9' {
				break
			}
			n = n*10 + int(r-'0')
		}
		if n > 0 {
			return n, true
		}
	}
	return 0, false
}

// runTeams splits the work between two teams, each with its own approach,
// and hands both back for the main agent to choose between.
func (l *LiveRuntime) runTeams(sessionID, taskID string, spec subagentSpec, prompt string, count int, cancelled <-chan struct{}) ToolOutcome {
	teams := 2
	if count < teams {
		count = teams
	}
	if count > MaxParallelSubagents {
		count = MaxParallelSubagents
	}
	perTeam := count / teams
	if perTeam < 1 {
		perTeam = 1
	}
	l.send(Event{Kind: EvRunNotice, SessionID: sessionID, TaskID: taskID,
		Text: fmt.Sprintf("Splitting the work between %d teams", teams)})

	approaches := []string{
		"Take the straightforward approach: the smallest change that does the job, clearly and safely.",
		"Take the thorough approach: cover the edge cases, make it right for the future, and say what it costs.",
	}
	type result struct {
		report string
		used   int
		err    error
	}
	results := make([]result, teams*perTeam)
	done := make(chan int, teams*perTeam)
	for t := 0; t < teams; t++ {
		for m := 0; m < perTeam; m++ {
			go func(t, m int) {
				teamPrompt := fmt.Sprintf("Your team's approach: %s\n\nThe task: %s",
					approaches[t%len(approaches)], prompt)
				report, used, err := l.runOneSubagent(sessionID, taskID, spec, teamPrompt, false, cancelled)
				results[t*perTeam+m] = result{report, used, err}
				done <- t*perTeam + m
			}(t, m)
		}
	}
	for i := 0; i < teams*perTeam; i++ {
		<-done
	}
	var b strings.Builder
	used := 0
	for t := 0; t < teams; t++ {
		fmt.Fprintf(&b, "=== team %d ===\n", t+1)
		for m := 0; m < perTeam; m++ {
			r := results[t*perTeam+m]
			if r.err != nil {
				fmt.Fprintf(&b, "--- member %d failed: %v\n", m+1, r.err)
				continue
			}
			used += r.used
			fmt.Fprintf(&b, "--- member %d ---\n%s\n", m+1, r.report)
		}
	}
	b.WriteString("\nBoth teams have reported. Choose which version to keep, and say why.")
	return ToolOutcome{true, fmt.Sprintf("%d teams reported back (%d tool calls)", teams, used),
		strings.TrimRight(b.String(), "\n")}
}

// runOneSubagent runs a single delegated agent and returns its report.
func (l *LiveRuntime) runOneSubagent(sessionID, taskID string, spec subagentSpec, prompt string, write bool, cancelled <-chan struct{}) (string, int, error) {
	t := l.Target()
	l.send(Event{Kind: EvRunNotice, SessionID: sessionID, TaskID: taskID,
		Text: spec.Label + " started: " + clipRunes(prompt, 90)})

	// A judge gets the screen: it is the one kind that cannot judge what it
	// cannot see.
	image := ""
	if spec.Kind == kindJudge {
		if png, err := CaptureScreen(); err == nil {
			if small, err := shrinkPNG(png, judgeImageWidth); err == nil {
				png = small
			}
			image = base64.StdEncoding.EncodeToString(png)
			l.send(Event{Kind: EvRunNotice, SessionID: sessionID, TaskID: taskID,
				Text: spec.Label + " took a screenshot of the screen"})
		} else {
			l.send(Event{Kind: EvRunNotice, SessionID: sessionID, TaskID: taskID,
				Text: "The screen could not be captured: " + err.Error()})
		}
	}

	var followups []any
	var last string
	used := 0
	rounds := spec.Rounds
	if rounds <= 0 {
		rounds = MaxSubagentRounds
	}
	for round := 0; round <= rounds; round++ {
		if isCancelled(cancelled) {
			return "", used, errCancelled
		}
		job := BuildSubagentJob(t.Preset, baseURLFor(t.Preset), t.Model, t.Effort, prompt, followups, write, spec, image)
		image = "" // the picture rides with the first request only
		text, calls, err := l.postWithRetry(sessionID, taskID, job, t.Preset, cancelled)
		if err != nil {
			if isCancelled(cancelled) {
				return "", used, errCancelled
			}
			return "", used, err
		}
		if strings.TrimSpace(text) != "" {
			last = text
		}
		if len(calls) == 0 {
			break
		}
		if round == rounds {
			last = strings.TrimSpace(last) + "\n\n(stopped after " +
				strconv.Itoa(rounds) + " tool rounds — report what you have)"
			break
		}

		followups = append(followups, toolFollowups(t.Preset, text, calls)...)
		var usedNames []string
		for _, c := range calls {
			if isCancelled(cancelled) {
				return "", used, errCancelled
			}
			if !SubagentTool(c.Name, write) {
				// The subagent cannot do what it asked for — a read-only one
				// trying to write, or either one trying to delegate again.
				followups = appendToolResult(followups, t.Preset, c,
					"This subagent may not use "+c.Name+". Report what you found instead.")
				continue
			}
			out := ExecuteTool(l.workspace, c)
			used++
			usedNames = append(usedNames, c.Name)
			followups = appendToolResult(followups, t.Preset, c, out.Detail)
		}
		// A trace of what the subagent is doing, so a long investigation
		// does not look like a hung run.
		l.send(Event{Kind: EvRunNotice, SessionID: sessionID, TaskID: taskID,
			Text: spec.Label + " used " + strings.Join(usedNames, ", ")})
	}

	report := strings.TrimSpace(last)
	if report == "" {
		report = "(the subagent returned nothing — try a narrower question)"
	}
	return clipRunes(report, MaxSubagentBytes), used, nil
}

// subagentCancelled is the outcome when the operator stopped the run while
// the subagent was working.
func subagentCancelled() ToolOutcome {
	return ToolOutcome{false, "subagent cancelled", "Error: the run was cancelled while the subagent was working"}
}

// clipRunes shortens s to n runes, marking the cut.
func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
