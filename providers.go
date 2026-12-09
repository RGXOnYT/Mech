package mech

import "strings"

// providers.go implements the ProviderID/Mode/Effort/SessionStatus vocabulary
// declared in types.go. Pure data lookups — no I/O, no state.

// ParseProvider maps user input to a preset, case-insensitively.
func ParseProvider(s string) (ProviderID, bool) {
	want := ProviderID(strings.ToLower(strings.TrimSpace(s)))
	for _, p := range AllProviders {
		if p == want {
			return p, true
		}
	}
	return "", false
}

// Label is the human-readable provider name.
func (p ProviderID) Label() string {
	switch p {
	case Mock:
		return "Mock"
	case Offline:
		return "Offline"
	case OpenRouter:
		return "OpenRouter"
	case OpenAI:
		return "OpenAI"
	case Anthropic:
		return "Anthropic"
	case Gemini:
		return "Gemini"
	case Opencode:
		return "OpenCode"
	case Ollama:
		return "Ollama"
	default:
		return string(p)
	}
}

// KeyEnv is the env var holding this provider's API key, if it needs one.
// Mock and Ollama are keyless.
func (p ProviderID) KeyEnv() string {
	switch p {
	case OpenRouter:
		return "OPENROUTER_API_KEY"
	case OpenAI:
		return "OPENAI_API_KEY"
	case Anthropic:
		return "ANTHROPIC_API_KEY"
	case Gemini:
		return "GEMINI_API_KEY"
	case Opencode:
		return "OPENCODE_API_KEY"
	default:
		return ""
	}
}

// NeedsKey reports whether the provider is unusable without an API key.
func (p ProviderID) NeedsKey() bool { return p.KeyEnv() != "" }

// DefaultModel is the model id used when the user does not choose one.
func (p ProviderID) DefaultModel() string {
	switch p {
	case OpenRouter:
		return "openai/gpt-4o-mini"
	case OpenAI:
		return "gpt-4o-mini"
	case Anthropic:
		return "claude-3-5-sonnet-20241022"
	case Gemini:
		return "gemini-2.0-flash"
	case Opencode:
		return "gpt-5-nano"
	case Ollama:
		return "llama3.1"
	case Offline:
		return ""
	default:
		return "mock"
	}
}

// BaseURL is the API root. Empty for Mock.
func (p ProviderID) BaseURL() string {
	switch p {
	case OpenRouter:
		return "https://openrouter.ai/api/v1"
	case OpenAI:
		return "https://api.openai.com/v1"
	case Anthropic:
		return "https://api.anthropic.com/v1"
	case Gemini:
		return "https://generativelanguage.googleapis.com/v1beta"
	case Opencode:
		// OpenCode Console (pay-as-you-go) speaks OpenAI chat completions at
		// /inference/openai/v1/chat/completions. The model list lives one
		// level up, at /inference/v1/models; models.go knows that exception.
		return "https://opencode.ai/inference/openai/v1"
	case Ollama:
		return "http://localhost:11434/v1"
	default:
		return ""
	}
}

// Protocol is the wire format this provider speaks.
func (p ProviderID) Protocol() Protocol {
	switch p {
	case Anthropic:
		return ProtoAnthropic
	case Gemini:
		return ProtoGemini
	default: // Mock and every OpenAI-compatible endpoint
		return ProtoOpenAI
	}
}

// BuiltinModels is the offline fallback list. Fresh slice per call so callers
// can filter it in place.
func (p ProviderID) BuiltinModels() []string {
	switch p {
	case OpenRouter:
		return []string{
			"openai/gpt-4o-mini",
			"anthropic/claude-3.5-sonnet",
			"google/gemini-2.0-flash-001",
			"deepseek/deepseek-chat",
		}
	case OpenAI:
		return []string{"gpt-4o-mini", "gpt-4o", "gpt-4.1-mini", "o3-mini"}
	case Anthropic:
		return []string{
			"claude-3-5-sonnet-20241022",
			"claude-3-5-haiku-20241022",
			"claude-3-opus-20240229",
		}
	case Gemini:
		return []string{"gemini-2.0-flash", "gemini-2.0-flash-lite", "gemini-1.5-pro"}
	case Opencode:
		// Console model ids are bare (the "opencode/" form is OpenCode's own
		// config syntax, not an API id). Kept short and current so the picker
		// is useful before the live /models fetch lands.
		return []string{
			"gpt-5-nano",
			"gpt-5.4-mini",
			"claude-sonnet-4-5",
			"claude-haiku-4-5",
			"gemini-3.5-flash",
			"deepseek-v4.1-flash",
			"kimi-k2.7-code",
			"glm-5.3-flash",
			"grok-4.7",
			"qwen3.8-flash",
		}
	case Ollama:
		return []string{"llama3.1", "qwen2.5-coder", "deepseek-coder-v2", "codellama"}
	default:
		// Mock has no model to offer; it is a test fixture and never
		// appears in the picker, so an empty list is the honest answer.
		return nil
	}
}

// Label is the short mode name shown in the UI.
func (m Mode) Label() string {
	switch m {
	case ModePlan:
		return "Plan"
	case ModeBuild:
		return "Build"
	case ModeAsk:
		return "Ask"
	case ModeReview:
		return "Review"
	case ModeResearch:
		return "Research"
	default:
		return "?"
	}
}

// Label is the short effort name.
func (e Effort) Label() string {
	switch e {
	case EffortLow:
		return "Low"
	case EffortMedium:
		return "Med"
	case EffortHigh:
		return "High"
	default:
		return "?"
	}
}

// Describe explains what the effort level does.
func (e Effort) Describe() string {
	switch e {
	case EffortLow:
		return "Fastest and cheapest; short reasoning budget."
	case EffortMedium:
		return "Balanced reasoning for everyday edits."
	case EffortHigh:
		return "Deep reasoning, slower and pricier."
	default:
		return ""
	}
}

// Label is the short status name.
func (s SessionStatus) Label() string {
	switch s {
	case StatusIdle:
		return "Idle"
	case StatusRunning:
		return "Running"
	case StatusNeedsInput:
		return "Needs input"
	case StatusComplete:
		return "Complete"
	case StatusFailed:
		return "Failed"
	default:
		return "?"
	}
}
