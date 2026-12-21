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
- **Reasoning streaming:** when a model exposes its thinking
  (`reasoning_content` / `reasoning` / `thinking` on OpenAI-compatible
  streams, Anthropic `thinking` blocks, Gemini thought parts), Mech shows it
  live in a separate collapsible THINK row, never mixed into the answer or
  replayed as history.
- **Self-verification:** after a Build run edits files, the harness runs the
  project's own checks (go vet, tsc, cargo check, ruff) and sends failures
  back to the model for repair (bounded to two rounds) before the run can
  finish. Failed tool calls also carry a short recovery hint (wrong path,
  stale `old_text`, outside sandbox).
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
- **Drawing** (`draw` tool, `/templates draw`): renders pictures into the
  workspace in four modes — `pixel` (a character grid + optional palette or
  pixel rects rasterized to PNG pixel art), `svg` (rect/circle/ellipse/line/
  polygon/path/text shapes written as an SVG document), `png` (the same shapes
  rasterized with the standard library) and `ascii` (plain text or character
  art saved as `.txt`). Output paths resolve inside the sandbox, and the tool
  is approval-gated like any other write so the approval band shows a preview
  before anything is drawn.

## The UI

Smoked-glass instrument window over a WebView2 surface, polling one JSON
snapshot. Twenty-two seasonal pixel-art themes follow the date — the four
seasons plus a holiday and observance calendar (New Year, Orthodox
Christmas, Lunar New Year, Valentine's Day, St. Patrick's Day, Easter,
April Fools, Cinco de Mayo, Europe Day, Children's Day, Fourth of July,
International Chess Day, Obon, 9/11 Memorial, Halloween, St. Nicholas,
Christmas Eve and Christmas) — and can be turned off or previewed in
Settings → Appearance (`?season=<name>` also previews via URL). Ctrl+C
copies highlighted text; a chime + OS notification fires when a response
finishes (Settings → "Sound when a response finishes").

The window also carries a horizontal tab strip under the title bar with its
own **New tab** button (`#hTabs` / `#hTabAdd`) mirroring the sidebar tabs.
Right-clicking any tab (sidebar or horizontal) opens the tab menu: Rename,
Fork into new tab, Duplicate tab (keep draft), Export Markdown/JSON, Copy
transcript, Close other tabs, Delete. Other quality-of-life touches: pressing
Enter while a run is streaming queues the next message (with a cancel chip)
instead of stopping the run, transcript rows have Copy buttons, search
supports whole-word and regex modes, long transcripts collapse older rows,
the tool log can expand to every call, the composer has live character/word/
token stats and an expand toggle (Ctrl+Shift+E), the approval band can wrap
long lines and offers **Always allow** for a tool, saved conversations show a
preview and can be deleted from the switcher, and Settings has Reset to
defaults and keyboard-shortcut help.

## Configuration

All in `%LOCALAPPDATA%\mech\`: `settings.json` (look, sound, compression,
skills, approvals, last provider/model/effort, window size), `memory.md`,
`AGENTS.md`, `mcp.json`, `plugins.json`, sealed key store, model cache,
snapshots. Per-project: `AGENTS.md`, `.mech/rules.md`, `.mech/mcp.json`,
`.mech/plugins.json` in the workspace.

**Proxy:** set `MECH_PROXY` to route provider HTTP traffic through a proxy.
`on`/`1`/`true`/`yes`/`default` selects the default `http://127.0.0.1:13538`
— port **MECH** in A1Z26 (M=13, E=5, C=3, H=8 → 13538). A bare port
(`8080`), `host:port`, or a full URL (`http://…`, `socks5://…`) is also
accepted; `off`/`0`/`false`/`none`/empty means direct. The current proxy is
shown in Settings and in the snapshot's `proxy` field.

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
