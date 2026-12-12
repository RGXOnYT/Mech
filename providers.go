package mech

import "strings"

// presetInfo is one provider preset's row. The original six providers keep
// their explicit switch cases below; every provider since lives here, so
// adding one is one map entry, not five edits. All of these speak the
// OpenAI-compatible wire format (Cohere via its compatibility endpoint,
// Perplexity at its root), which is the default protocol.
type presetInfo struct {
	label, keyEnv, baseURL, defModel string
	models                           []string
}

var extraPresets = map[ProviderID]presetInfo{
	ZAI:         {"Z.ai", "ZAI_API_KEY", "https://api.z.ai/api/paas/v4", "glm-4.6", []string{"glm-4.6", "glm-4.5", "glm-4.5-air", "glm-4-plus"}},
	DeepSeek:    {"DeepSeek", "DEEPSEEK_API_KEY", "https://api.deepseek.com", "deepseek-chat", []string{"deepseek-chat", "deepseek-reasoner"}},
	Groq:        {"Groq", "GROQ_API_KEY", "https://api.groq.com/openai/v1", "llama-3.3-70b-versatile", []string{"llama-3.3-70b-versatile", "openai/gpt-oss-120b", "deepseek-r1-distill-llama-70b"}},
	Mistral:     {"Mistral", "MISTRAL_API_KEY", "https://api.mistral.ai/v1", "mistral-large-latest", []string{"mistral-large-latest", "codestral-latest", "devstral-medium-latest"}},
	XAI:         {"xAI", "XAI_API_KEY", "https://api.x.ai/v1", "grok-4", []string{"grok-4", "grok-3-mini"}},
	Moonshot:    {"Moonshot (Kimi)", "MOONSHOT_API_KEY", "https://api.moonshot.ai/v1", "kimi-k2-0905-preview", []string{"kimi-k2-0905-preview", "kimi-k2-turbo-preview", "moonshot-v1-8k"}},
	MiniMax:     {"MiniMax", "MINIMAX_API_KEY", "https://api.minimax.io/v1", "MiniMax-M2", []string{"MiniMax-M2", "MiniMax-M1-80k", "MiniMax-Text-01"}},
	Qwen:        {"Qwen (DashScope)", "DASHSCOPE_API_KEY", "https://dashscope-intl.aliyuncs.com/compatible-mode/v1", "qwen3-coder-plus", []string{"qwen3-coder-plus", "qwen-plus", "qwen-max"}},
	Together:    {"Together", "TOGETHER_API_KEY", "https://api.together.xyz/v1", "meta-llama/Llama-3.3-70B-Instruct-Turbo", []string{"meta-llama/Llama-3.3-70B-Instruct-Turbo", "deepseek-ai/DeepSeek-V3.1", "Qwen/Qwen3-Coder-480B-A35B-Instruct"}},
	Fireworks:   {"Fireworks", "FIREWORKS_API_KEY", "https://api.fireworks.ai/inference/v1", "accounts/fireworks/models/llama-v3p3-70b-instruct", []string{"accounts/fireworks/models/llama-v3p3-70b-instruct", "accounts/fireworks/models/deepseek-v3p1", "accounts/fireworks/models/qwen3-coder-480b-a35b-instruct"}},
	Cerebras:    {"Cerebras", "CEREBRAS_API_KEY", "https://api.cerebras.ai/v1", "llama3.3-70b", []string{"llama3.3-70b", "llama3.1-8b"}},
	SiliconFlow: {"SiliconFlow", "SILICONFLOW_API_KEY", "https://api.siliconflow.cn/v1", "deepseek-ai/DeepSeek-V3", []string{"deepseek-ai/DeepSeek-V3", "Qwen/Qwen2.5-Coder-32B-Instruct", "THUDM/glm-4-9b-chat"}},
	Perplexity:  {"Perplexity", "PERPLEXITY_API_KEY", "https://api.perplexity.ai", "sonar", []string{"sonar", "sonar-pro"}},
	Cohere:      {"Cohere", "COHERE_API_KEY", "https://api.cohere.ai/compatibility/v1", "command-a-03-2025", []string{"command-a-03-2025", "command-r7b-12-2024"}},
	LMStudio:    {"LM Studio", "", "http://127.0.0.1:1234/v1", "llama-3.2-3b-instruct", []string{"llama-3.2-3b-instruct", "qwen2.5-coder-7b-instruct"}},
	Vercel:      {"Vercel AI Gateway", "AI_GATEWAY_API_KEY", "https://ai-gateway.vercel.sh/v1", "anthropic/claude-sonnet-4.5", []string{"anthropic/claude-sonnet-4.5", "openai/gpt-5", "google/gemini-2.5-pro"}},
}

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
	/* The spellings people actually type: the brand domains and model
	   families, not the preset ids. */
	switch want {
	case "z.ai", "zhipu", "glm":
		return ZAI, true
	case "kimi":
		return Moonshot, true
	case "dashscope", "alibaba":
		return Qwen, true
	case "lm-studio", "lm_studio":
		return LMStudio, true
	case "ai-gateway", "vercel-ai-gateway":
		return Vercel, true
	}
	return "", false
}

// Label is the human-readable provider name.
func (p ProviderID) Label() string {
	switch p {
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
		if info, ok := extraPresets[p]; ok {
			return info.label
		}
		return string(p)
	}
}

// KeyEnv is the env var holding this provider's API key, if it needs one.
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
		if info, ok := extraPresets[p]; ok {
			return info.keyEnv
		}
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
		return "llama3.2"
	case Offline:
		return ""
	default:
		if info, ok := extraPresets[p]; ok {
			return info.defModel
		}
		return ""
	}
}

// BaseURL is the API root. Empty for Offline.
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
		// Local daemon, OpenAI-compatible surface. MECH_BASE_URL can point
		// this at a remote Ollama instead.
		return "http://127.0.0.1:11434/v1"
	default:
		if info, ok := extraPresets[p]; ok {
			return info.baseURL
		}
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
	default: // every OpenAI-compatible endpoint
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
		return []string{"llama3.2", "qwen2.5-coder", "mistral"}
	default:
		if info, ok := extraPresets[p]; ok {
			return append([]string{}, info.models...)
		}
		// Offline has no model to offer, so an empty list is the honest answer.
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
	case EffortXHigh:
		return "XHigh"
	case EffortMax:
		return "Max"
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
	case EffortXHigh:
		return "Extra-deep reasoning where the model supports it."
	case EffortMax:
		return "Maximum reasoning the model offers (clamped to its ceiling where unsupported)."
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
