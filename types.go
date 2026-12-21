// Package mech is a terminal coding-agent workbench.
//
// This file is types only. Every function lives with its implementation in a
// sibling file, so the vocabulary has exactly one home and implementations can
// be read without hunting.
//
// The pieces: a Runtime seam with a live implementation (real provider, real
// tools) plus an offline placeholder; a Workspace sandbox that file tools
// cannot escape; and an App holding all the app state, kept free of I/O so
// it stays testable.
package mech

import "time"

// ---------------------------------------------------------------------------
// Providers
// ---------------------------------------------------------------------------

// ProviderID identifies a model provider preset.
type ProviderID string

const (
	Offline     ProviderID = "offline"
	OpenRouter  ProviderID = "openrouter"
	OpenAI      ProviderID = "openai"
	Anthropic   ProviderID = "anthropic"
	Gemini      ProviderID = "gemini"
	Opencode    ProviderID = "opencode"
	Ollama      ProviderID = "ollama"
	ZAI         ProviderID = "zai"
	DeepSeek    ProviderID = "deepseek"
	Groq        ProviderID = "groq"
	Mistral     ProviderID = "mistral"
	XAI         ProviderID = "xai"
	Moonshot    ProviderID = "moonshot"
	MiniMax     ProviderID = "minimax"
	Qwen        ProviderID = "qwen"
	Together    ProviderID = "together"
	Fireworks   ProviderID = "fireworks"
	Cerebras    ProviderID = "cerebras"
	SiliconFlow ProviderID = "siliconflow"
	Perplexity  ProviderID = "perplexity"
	Cohere      ProviderID = "cohere"
	LMStudio    ProviderID = "lmstudio"
	Vercel      ProviderID = "vercel"
)

// AllProviders is every preset, in menu order.
var AllProviders = []ProviderID{OpenRouter, OpenAI, Anthropic, Gemini, Opencode, Ollama,
	ZAI, DeepSeek, Groq, Mistral, XAI, Moonshot, MiniMax, Qwen, Together, Fireworks,
	Cerebras, SiliconFlow, Perplexity, Cohere, LMStudio, Vercel}

// Protocol is a provider wire format.
type Protocol int

const (
	ProtoOpenAI    Protocol = iota // OpenAI-compatible chat/completions
	ProtoAnthropic                 // Anthropic messages
	ProtoGemini                    // Google generateContent
)

// ---------------------------------------------------------------------------
// Modes and effort
// ---------------------------------------------------------------------------

// Mode is the per-session operating mode.
type Mode int

const (
	ModePlan     Mode = iota // outline only, never runs tools
	ModeBuild                // runs tools behind approval gates
	ModeAsk                  // answers, never runs tools
	ModeReview               // reads and judges, never changes anything
	ModeResearch             // reads the workspace and the web, cites its sources
)

// AllModes in menu order. Ask is retired (saved Ask sessions read as
// Build); Review and Research live on as skills whose implied mode still
// gates tools, but they are no longer modes in the roster or the cycle.
var AllModes = []Mode{ModePlan, ModeBuild}

// ModeTools are the tools a mode may call. A mode that cannot change
// anything is not offered the tools that would.
func (m Mode) ModeTools() []string {
	switch m {
	case ModeBuild:
		out := append([]string{}, AllowedTools...)
		out = append(out, MCPNames()...)
		return append(out, PluginNames()...)
	case ModeReview:
		return []string{"read_file", "multi_read", "list_files", "dir", "search", "grep", "glob"}
	case ModeResearch:
		return []string{"read_file", "multi_read", "list_files", "dir", "search", "grep", "glob", "diagnostics", "lsp",
			"websearch", "fetch", "browser", "todo", "remember", "memory", "session_search", "skill"}
	default:
		return nil
	}
}

// Effort is the reasoning-effort setting passed to providers that accept one.
type Effort int

const (
	EffortLow Effort = iota
	EffortMedium
	EffortHigh
	// EffortXHigh and EffortMax follow the newer reasoning models (GPT-5.x,
	// Anthropic max, …). Appended after High so saved effort ids keep their
	// meaning; the wire layer clamps per protocol/model where a level the
	// model cannot take would otherwise be sent.
	EffortXHigh
	EffortMax
)

// AllEfforts in menu order.
var AllEfforts = []Effort{EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax}

// ---------------------------------------------------------------------------
// Conversation
// ---------------------------------------------------------------------------

// Turn is one prior user/assistant exchange, used for multi-turn context.
// Images are the pictures that came with that user message, so a follow-up
// question still sees the screenshot instead of a model that forgot it.
type Turn struct {
	User      string
	Assistant string
	Images    []ChatImage
}

// EntryKind discriminates TranscriptEntry.
type EntryKind int

const (
	EntryUser EntryKind = iota
	EntryAssistant
	EntryTool
	EntrySystem
	EntryGoal
	// EntryReasoning is the model's visible thinking trace, streamed as it
	// arrives when the provider exposes one. It is never replayed as history.
	EntryReasoning
)

// SessionStatus is the coarse state shown in the UI.
type SessionStatus int

const (
	StatusIdle SessionStatus = iota
	StatusRunning
	StatusNeedsInput
	StatusComplete
	StatusFailed
)

// TranscriptEntry is one rendered row in a session transcript. Exactly the
// fields relevant to Kind are meaningful; the rest are zero.
type TranscriptEntry struct {
	Kind      EntryKind
	ID        string
	Text      string
	Success   bool
	Tool      string
	Summary   string
	CreatedAt time.Time
	// Attachments are the files that rode with this prompt, so the transcript
	// shows what the model was given after the composer is empty.
	Attachments []Attachment `json:"attachments,omitempty"`
}

// PendingApproval is a tool call waiting on the operator.
type PendingApproval struct {
	CallID string
	Tool   string
	Reason string
	// Args are the call's string arguments, so the GUI can show what the
	// tool would actually do instead of only its name.
	Args map[string]string
}

// QuestionOption is one tappable choice on a structured question.
type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// PendingQuestion is a question the agent asked, waiting on the operator.
type PendingQuestion struct {
	CallID string
	// Questions holds the agent's questions, one per line.
	Questions string
	// Header is the short label shown above the options, if any.
	Header string
	// Options are the structured choices (OpenCode-style); empty means
	// the operator just types an answer.
	Options  []QuestionOption
	Multiple bool
}

// Session is one tab.
type Session struct {
	ID         string
	Title      string
	Workspace  string
	Mode       Mode
	Status     SessionStatus
	Goal       string
	Draft      string
	Transcript []TranscriptEntry
	// Attachments are files the operator selected but has not sent yet.
	Attachments []Attachment
	ActiveTask  string
	// Style holds the operator's conventions for this session ("use tabs",
	// "be terse"), and Rules the project's own instructions. Both ride along
	// with every prompt.
	Style string
	Rules string
	// Skill is the selected way of working (build, plan, review,
	// research, or an operator-defined skill). Mode follows from it.
	Skill string
	// Autonomy says how much the agent may decide on its own.
	Autonomy string
	// Budget caps the estimated tokens this session may spend. Zero means no
	// cap.
	Budget int
	// Spent is what the session has used so far.
	Spent int
	// Pinned holds the indexes of the transcript rows worth keeping.
	Pinned []int
	// Record is the last run's tool calls, so /replay can show the sequence
	// of decisions without running anything again.
	Record []ToolRecord
	// PendingApprovals are the tool calls waiting on a Ctrl+Y / Ctrl+N.
	PendingApprovals []PendingApproval
	// PendingQuestion is the question the agent asked, if it asked one.
	PendingQuestion *PendingQuestion
}

// ToolRecord is one tool call in a run's record.
type ToolRecord struct {
	Tool    string `json:"tool"`
	Summary string `json:"summary"`
	Success bool   `json:"success"`
}

// UIPrefs are the operator's display preferences: how the window looks, not
// what the agent may do.
type UIPrefs struct {
	Theme    string `json:"theme"`    // dark | light
	Accent   string `json:"accent"`   // #rrggbb
	Compact  bool   `json:"compact"`  // tighter transcript
	FontSize int    `json:"fontSize"` // composer font size in px
	Layout   string `json:"layout"`   // wide | focus | inspector
}

// DefaultUIPrefs is the look the app starts with.
func DefaultUIPrefs() UIPrefs {
	return UIPrefs{Theme: "dark", Accent: "#22d3ee", Compact: false, FontSize: 13, Layout: "wide"}
}

// SessionManager owns every tab and the active selection.
type SessionManager struct {
	Tabs   []*Session
	Active string
}

// ---------------------------------------------------------------------------
// Runtime events
// ---------------------------------------------------------------------------

// EventKind discriminates Event.
type EventKind int

const (
	EvRunStarted EventKind = iota
	EvRunFinished
	EvRunFailed
	EvAssistantDelta
	EvToolProposed
	EvApprovalRequired
	EvToolStarted
	EvToolOutput
	EvToolFinished
	// EvRunNotice is operator-facing progress inside a run that is still
	// alive — a rate-limit pause before a retry, for instance. It is not
	// assistant output and must never be labeled as such.
	EvRunNotice
	// EvReasoningDelta carries a fragment of the model's reasoning trace
	// (DeepSeek reasoning_content, OpenRouter reasoning, Anthropic thinking,
	// Gemini thought parts). It is shown separately from the answer.
	EvReasoningDelta
)

// Event is one thing that happened during a run. The runtime publishes these;
// the app folds them into the transcript. Only fields relevant to Kind are set.
type Event struct {
	Kind      EventKind
	SessionID string
	TaskID    string
	// Text carries assistant output and tool output chunks.
	Text string
	// Tool and Summary describe the call for the approval prompt and the
	// completed-row label.
	Tool    string
	Summary string
	// CallID ties propose/approve/start/output/finished together.
	CallID  string
	Reason  string
	Outcome string
	Success bool
	// Args carries a tool call's string arguments for the approval preview.
	Args map[string]string
}

// RunOutcome is how a run ended, reported as Event.Outcome on EvRunFinished.
type RunOutcome string

const (
	OutcomeComplete RunOutcome = "complete"
	OutcomeDenied   RunOutcome = "denied-by-approver"
	OutcomePlan     RunOutcome = "plan_complete"
	OutcomeAsk      RunOutcome = "ask_complete"
)

// ApprovalMode is how much the app asks before a tool runs.
type ApprovalMode int

const (
	// ApprovalZero asks about every call, including reads.
	ApprovalZero ApprovalMode = iota
	// ApprovalBalanced asks only about the calls that change something.
	ApprovalBalanced
	// ApprovalFull asks about nothing: every call runs.
	ApprovalFull
	// ApprovalCustom asks about whatever the per-tool list says.
	ApprovalCustom
)

// ApprovalModeLabel names a mode for the UI.
func (m ApprovalMode) Label() string {
	switch m {
	case ApprovalBalanced:
		return "Balanced"
	case ApprovalFull:
		return "Full"
	case ApprovalCustom:
		return "Custom"
	default:
		return "Zero"
	}
}

// ParseApprovalMode maps a persisted mode id ("zero", "balanced", "full",
// "custom") back to its ApprovalMode. Unknown ids read as Zero, the
// fail-closed default.
func ParseApprovalMode(s string) ApprovalMode {
	switch s {
	case "balanced":
		return ApprovalBalanced
	case "full":
		return ApprovalFull
	case "custom":
		return ApprovalCustom
	default:
		return ApprovalZero
	}
}

// ApprovalPolicy says which tool calls need an explicit yes.
type ApprovalPolicy struct {
	Mode ApprovalMode
	// Tools is the per-tool allow-list used by the custom mode. A tool that
	// is not in the map is treated as "ask".
	Tools map[string]bool
}

// ApprovalPolicyZero asks about everything.
func ApprovalPolicyZero() ApprovalPolicy {
	return ApprovalPolicy{Mode: ApprovalZero, Tools: map[string]bool{}}
}

// ApprovalPolicyBalanced asks only about the calls that change something.
func ApprovalPolicyBalanced() ApprovalPolicy {
	p := ApprovalPolicy{Mode: ApprovalBalanced, Tools: map[string]bool{}}
	for _, t := range AllowedTools {
		p.Tools[t] = !riskyTool(t, nil)
	}
	return p
}

// ApprovalPolicyFull approves everything.
func ApprovalPolicyFull() ApprovalPolicy {
	p := ApprovalPolicy{Mode: ApprovalFull, Tools: map[string]bool{}}
	for _, t := range AllowedTools {
		p.Tools[t] = true
	}
	return p
}

// Allows reports whether a call may run without asking. args are the call's
// arguments, which decide some calls: a subagent that may write is a
// different animal from one that only reads.
func (p ApprovalPolicy) Allows(name string, args map[string]string) bool {
	switch p.Mode {
	case ApprovalFull:
		return true
	case ApprovalBalanced:
		return !riskyTool(name, args)
	case ApprovalCustom:
		return p.Tools[name]
	default:
		return false
	}
}

// riskyTool reports whether a call changes something on the machine. Reads
// are safe; anything that writes, deletes, runs or launches is not. A tool
// that is not on the safe list is risky, so a new tool asks by default.
func riskyTool(name string, args map[string]string) bool {
	switch name {
	case "read_file", "multi_read", "list_files", "dir", "search", "grep", "glob",
		"todo", "websearch", "fetch", "questionnaire":
		return false
	case "subagent":
		// A subagent that only reads is a read; one that may write is not.
		return args["write"] == "true"
	}
	return true
}

// Runtime is the seam between the app and whatever answers prompts.
type Runtime interface {
	// StartRun begins work for a prompt and returns the task id. It fails fast
	// if the session already has a live run.
	StartRun(sessionID, prompt string, mode Mode, history []Turn, opts ...RunOption) (string, error)
	CancelRun(sessionID, taskID string) error
	Approve(callID string) error
	Deny(callID, reason string) error
	// Answer carries the operator's reply to a question the agent asked.
	Answer(callID, text string) error
	// Usage reports the estimated tokens a session has spent.
	Usage(sessionID string) int
	// Subscribe returns run events. Events are dropped rather than blocking the
	// run when a receiver lags.
	Subscribe() <-chan Event
	// Label is a short human description of the current target.
	Label() string
	// Workspace is the tool sandbox root, or "" when tools are unavailable.
	Workspace() string
	// Close shuts the runtime down and stops its goroutines.
	Close()
}

// LiveTarget is the provider/model/effort a runtime is currently pointed at.
type LiveTarget struct {
	Preset ProviderID
	Model  string
	Effort Effort
}

// RunOption carries the parts of a prompt that are not plain text. Images are
// sent with the first request only: later tool rounds already have the user
// turn and re-uploading every picture would multiply the bill.
type RunOption struct {
	Images []ChatImage
}
