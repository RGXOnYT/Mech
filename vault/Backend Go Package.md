---
tags: [mech, backend]
---

# Backend — the `mech` package

One Go package in `MechGo/*.go`, plus two supporting packages:
`desktop` (Wails shell + HTTP API) and the test suite. Files group by job:

## App core

| File | Job |
|---|---|
| `types.go` | Vocabulary: ProviderID, Mode, Effort, ToolCall, Runtime interface, ApprovalPolicy |
| `app.go` | The state machine: sessions, submit, slash dispatch glue, settings application, picker |
| `host.go` | Runtime event pump + action queue shared by GUI and headless |
| `runtime.go` | Offline runtime + runtime selection helpers |
| `offline.go` | Offline placeholder runtime (window works, runs refuse) |
| `session.go` / `sessions.go` | Session model, transcript, save/resume/fork persistence |
| `gui.go` | `Snapshot` DTOs + the mouse setters the window calls |

## Agent loop + wire

| File | Job |
|---|---|
| `live.go` | LiveRuntime: streaming run loop, approval awaiting, tool execution incl. subagents/MCP/plugins, compression between rounds, 429/backoff handling |
| `wire.go` | Request building per protocol (OpenAI / Anthropic / Gemini), canonical tool defs, system prompts |
| `stream.go` | SSE streaming parsers per protocol shape |
| `providers.go` | Preset rows: labels, key envs, base URLs, default/builtin models |
| `models.go` | Live `/models` fetch + parsing (context windows, effort hints) |
| `modelcache.go` | Persisted catalog cache so the picker opens populated |

## Tools + sandbox

| File | Job |
|---|---|
| `tools.go` | Workspace jail (`Resolve`), file tools, edit machinery, formatter |
| `toolbridge.go` | ToolCall → workspace dispatch, allow-list, human descriptions |
| `patch.go` | Unified-diff engine (create/delete/rename, all-or-nothing) |
| `processes.go` | Background process registry (start/poll/kill/list) |
| `shell.go` | powershell/cmd runner + git allow-list |
| `search.go` | substring/regex search + glob walking |
| `web.go` | websearch (DuckDuckGo HTML), fetch-to-text, http_request |
| `image.go` | image attachment handling |
| `attachments.go` | composer attachments: sniff, store, inline |
| `screen_windows.go` / `screen_other.go` | screenshot capture per-OS |

## Memory, rules, snapshots

| File | Job |
|---|---|
| `memory.go` | `memory.md` load/add/clear + profile dir helper |
| `snapshots.go` | Pre-write file snapshots for /undo (file tools only) |
| `commands.go` | slash commands incl. /rules, /memory, /undo, /mcp, /plugin |
| `commands_extra.go` | the rest of the slash surface + projectRules() |
| `settings.go` | settings.json persistence + normalization (versioned defaults) |
| `keystore.go` | API keys, DPAPI-sealed on Windows (`dpapi_windows.go`), env fallback |

## Extensibility

| File | Job |
|---|---|
| `mcp.go` | MCP stdio client: spawn, handshake, tools/list, tools/call |
| `plugins.go` | Plugin manager: spawn, tool registry, before/after hooks, install/remove |
| `skills.go` | Built-in + custom skills, mode mapping |
| `subagents.go` | Delegation kinds (research/testing/debug/design/blitz/judge/vote/teams) |
| `todo.go` | The agent's task list store |

## Desktop shell (`desktop/`)

| File | Job |
|---|---|
| `main.go` | Wails entrypoint; `-headless` serves the same UI over HTTP |
| `app.go` | JSON API (`/api/state`, `/api/act`, `/api/attach`, `/api/browse`) + window controls |
| `frontend/dist/` | The shipped frontend (no build step; embedded by Wails) |
| `verify.js` / `cmdcheck.js` | Browser E2E rig (stub provider + headless Chromium) |

Notes: `fake_test.go` is the in-process fake runtime every unit test
drives; `e2e_test.go` + `desktop/verify.js` are the two integration
layers. See [[Build Verify and Release]].
