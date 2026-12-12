---
tags: [mech, providers]
---

# Providers and Models

22 presets (`types.go` `AllProviders`, rows in `providers.go`). The
original six have explicit switch cases; everything since lives in the
`extraPresets` table — adding a provider is one map entry (label, key
env, base URL, default model, builtin fallback list).

| Preset | Key env | Default model | Notes |
|---|---|---|---|
| openrouter | OPENROUTER_API_KEY | openai/gpt-4o-mini | catalog with context windows + effort hints |
| openai | OPENAI_API_KEY | gpt-4o-mini | |
| anthropic | ANTHROPIC_API_KEY | claude-3-5-sonnet-20241022 | own protocol + version header |
| gemini | GEMINI_API_KEY | gemini-2.0-flash | own protocol, key via query param |
| opencode | OPENCODE_API_KEY | gpt-5-nano | Console; models list lives one path up (exception in models.go) |
| ollama | — | llama3.2 | keyless local daemon |
| zai | ZAI_API_KEY | glm-4.6 | aliases: `z.ai`, `zhipu`, `glm` |
| deepseek | DEEPSEEK_API_KEY | deepseek-chat | |
| groq | GROQ_API_KEY | llama-3.3-70b-versatile | |
| mistral | MISTRAL_API_KEY | mistral-large-latest | |
| xai | XAI_API_KEY | grok-4 | |
| moonshot | MOONSHOT_API_KEY | kimi-k2-0905-preview | alias `kimi` (Kimi) |
| minimax | MINIMAX_API_KEY | MiniMax-M2 | |
| qwen | DASHSCOPE_API_KEY | qwen3-coder-plus | DashScope intl compatible-mode |
| together | TOGETHER_API_KEY | meta-llama/Llama-3.3-70B-Instruct-Turbo | |
| fireworks | FIREWORKS_API_KEY | accounts/fireworks/models/llama-v3p3-70b-instruct | |
| cerebras | CEREBRAS_API_KEY | llama3.3-70b | |
| siliconflow | SILICONFLOW_API_KEY | deepseek-ai/DeepSeek-V3 | |
| perplexity | PERPLEXITY_API_KEY | sonar | no /models listing; builtins carry it |
| cohere | COHERE_API_KEY | command-a-03-2025 | via compatibility endpoint |
| lmstudio | — | llama-3.2-3b-instruct | keyless local server |
| vercel | AI_GATEWAY_API_KEY | anthropic/claude-sonnet-4.5 | aliases `ai-gateway`, `vercel-ai-gateway` |

Not included: Azure OpenAI (per-resource endpoints), AWS Bedrock
(SigV4 signing), GitHub Copilot (OAuth device flow) — none are a preset row.

## How models get picked

- At boot the app fetches every *connected* provider's live `/models`
  catalog in the background (saved key, or a keyless local daemon), so
  the picker opens on the real list. Last launch's catalogs are cached
  on disk (`modelcache.go`) and hydrated instantly.
- `parseModelInfo` accepts both `data[]` and `models[]` shapes, several
  context-window field names, and reported effort levels
  (`supported_parameters` / `reasoning.supported_effort_levels`). A known
  effort list that lacks the chosen level suppresses the reasoning knob
  entirely instead of sending a parameter the model rejects.
- With no key/catalog, `BuiltinModels()` is the honest fallback (e.g.
  Perplexity has no listing endpoint, so its builtins carry it).
- Keys resolve: saved keystore (DPAPI) → env var (`KeyEnv`) → none.
  Choosing a keyless preset in the picker opens the key prompt instead
  of dead-ending. Rate-limit headers become the RATE readout; a 429 is
  retried once when `Retry-After` is short, then cooled down in the
  composer rather than silently spending another request.

## Protocols

`ProtoOpenAI` (chat/completions, incl. streaming SSE in `stream.go`),
`ProtoAnthropic` (messages), `ProtoGemini` (generateContent). Tool defs
are canonical OpenAI shape (`wire.go` `toolDefs`) translated per
protocol; MCP/plugin tools append in the same shape. `MECH_BASE_URL`
overrides the base for OpenAI-compatible presets (self-hosted gateways).
