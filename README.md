# Mech

A coding-agent workbench for Windows: a Go agent harness with a polished
Wails desktop UI. Bring your own provider key — Mech plans, reads, edits,
runs, tests and ships code with you, behind an approval gate on every
mutating tool call, inside a workspace sandbox its tools cannot escape.

**Official repo: https://github.com/RGXOnYT/Mech**

## Quick start

```
./build.ps1        # builds the one canonical binary: .\mech.exe (Wails)
./mech.exe         # launch the window
```

- `mech <folder>`, `mech -workspace <folder>`, or `MECH_WORKSPACE=<folder>`
  opens that folder as the workspace. Typing `mech` in a terminal opens
  the folder you're standing in. Otherwise the last-used workspace reopens
  (fresh installs start in a scratch workspace under `%TEMP%\mech-sandbox`).
- `mech.exe -headless -addr 127.0.0.1:8749` serves the same UI over HTTP.
- Connect a provider with `/connect` (or Settings → Providers): 22 presets
  — OpenRouter, OpenAI, Anthropic, Gemini, OpenCode, Ollama, Z.ai, DeepSeek,
  Groq, Mistral, xAI, Moonshot/Kimi, MiniMax, Qwen, Together, Fireworks,
  Cerebras, SiliconFlow, Perplexity, Cohere, LM Studio, Vercel AI Gateway.
  Keys can also come from env vars (`ZAI_API_KEY`, `DEEPSEEK_API_KEY`, …).

## The harness

- **Agent loop** with streaming, tool rounds, auto-compression, budgets,
  and a retry ladder (1s, 2s, 4s, 8s, 16s, then +1s steps) for transient
  provider failures.
- **Tools:** read/write/edit/multi-edit, unified-diff `patch`, `format_file`,
  search/grep/glob, shell + git, background `process`, `http_request`,
  web search/fetch, screenshots, `todo`, `questionnaire` (structured
  multiple-choice questions), subagents (research/debug/judge/vote/teams…),
  and `remember`.
- **Approval gate:** Zero / Balanced / Full / Custom policies, persisted
  across launches, with live diff previews. Unknown tools ask by default.
- **Sandbox:** every model-supplied path is resolved and confined to the
  workspace by construction (no `..`, absolute paths, UNC, devices, or
  symlink escapes).
- **Undo:** file-changing tools snapshot their targets first — `/undo`
  restores, `/snapshots` counts.
- **Memory & rules:** `memory.md` long-term memory (`/memory`) and
  auto-loaded `AGENTS.md` standing instructions ride along on every prompt.
- **Skills:** built-ins (Plan, Review, Research, Debug, Test, …) plus your
  own, managed in Settings. Modes are skills: Plan/Build in the mode switch,
  Review/Research via the skills menu.

## Extending Mech

- **MCP servers** (`/mcp`): declare them in `mcp.json` (profile dir or
  `.mech/mcp.json`); their tools register as `mcp__<server>__<tool>`.
- **Plugins** (`/plugin`): npm/npx or local Node programs with tools plus
  `beforeTool`/`afterTool` hooks. `/plugin install <npm-name|./path.js>`
  hot-adds one without relaunching. See `examples/plugin-echo/`.
- **Bundles** (`/bundles`): one-click sets of skills + MCP servers +
  plugins. The shipped **Roblox Studio** bundle installs 23 Roblox skills
  (vendored from [EL4CTEO/roblox-skills](https://github.com/EL4CTEO/roblox-skills),
  MIT) and the official Roblox Studio MCP server.

## The UI

Smoked-glass instrument window over a WebView2 surface, polling one JSON
snapshot. Seasonal pixel-art themes follow the date (Christmas owns
Dec 24–27) and can be turned off in Settings → Appearance. Ctrl+C copies
highlighted text; a chime + OS notification fires when a response finishes
(Settings → "Sound when a response finishes").

## Configuration

All in `%LOCALAPPDATA%\mech\`: `settings.json` (look, sound, compression,
skills, approvals, last provider/model/effort, window size), `memory.md`,
`AGENTS.md`, `mcp.json`, `plugins.json`, sealed key store, model cache,
snapshots. Per-project: `AGENTS.md`, `.mech/rules.md`, `.mech/mcp.json`,
`.mech/plugins.json` in the workspace.

## Development

```
go test ./...                 # hermetic unit/integration tests
cd desktop && node verify.js  # full browser E2E (stub provider + Chromium)
./build.ps1                   # release binary -> .\mech.exe
```

`vault/` is an Obsidian vault documenting the codebase;
`graphify-out/` (git-ignored) holds the generated knowledge graph
(`graph.html`, `GRAPH_REPORT.md`, `graph.json`) — rebuild with
`graphify .` or `/graphify` in an agent that has the skill.

## License

Apache License 2.0 — see [LICENSE](LICENSE). The vendored Roblox skills
under `bundles/roblox-skills/` are MIT, © EL4CTEO (see
`bundles/roblox-skills/UPSTREAM-LICENSE.txt`).
