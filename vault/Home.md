---
tags: [mech, moc]
aliases: [index]
---

# Mech — codebase vault

Mech is a Windows coding-agent workbench: a Go backend (`mech` package + a
Wails desktop shell) driving a single-page frontend, with a sandboxed tool
surface, an approval gate on every mutating call, persistent sessions,
long-term memory, MCP servers and npm/npx plugins.

Open this folder (`MechGo/vault`) as the vault. Start here, then follow links.

## Map of the codebase

- [[Architecture]] — how the pieces fit: runtime seam, host pump, snapshot
  polling, and the security model.
- [[Backend Go Package]] — every Go file grouped by job, in `MechGo/*.go`.
- [[Frontend Wails UI]] — `desktop/frontend/dist/` — the polished part.
- [[Tools and Sandbox]] — the model's tool surface and the path jail.
- [[Providers and Models]] — 22 provider presets, live catalogs, efforts.
- [[Sessions Memory and Rules]] — workbench restore, memory.md, AGENTS.md.
- [[Subagents and Skills]] — modes, built-in/custom skills, delegation kinds.
- [[MCP and Plugins]] — external tool servers and hookable npx plugins.
- [[Build Verify and Release]] — build.ps1, go test, the browser verify rig.

## The one-paragraph version

A prompt enters through the frontend, becomes a slash command or a run on
the `App` state machine (`app.go`), and is executed by a `Runtime` — live
provider + real tools, or the offline placeholder. The model proposes tool
calls; each one is described, gated behind operator approval (policy in
`types.go`), snapshotted if it mutates files, executed inside the
workspace sandbox, and its result fed back into the loop until the model
answers or the round cap (25) is hit. The window never holds state of its
own: it polls one JSON snapshot every 250ms and posts actions.

## Key entry points

| What | Where |
|---|---|
| Desktop window | `desktop/main.go` (Wails) |
| Headless server | `mech.exe -headless -addr 127.0.0.1:8765` |
| HTTP/JSON API | `desktop/app.go` (`/api/state`, `/api/act`) |
| App state machine | `app.go` |
| Agent loop | `live.go` (`LiveRuntime.run`) |
| Wire formats | `wire.go`, `stream.go` |
| Tool execution | `toolbridge.go` → `tools.go` |
| Build the exe | `build.ps1` (Wails only — plain `go build` makes a broken binary) |
| Browser verify | `desktop/verify.js` |

## Standing context files

- `%LOCALAPPDATA%\mech\settings.json` — look, sound, compression, skills
- `%LOCALAPPDATA%\mech\memory.md` — long-term memory (`/memory`, `remember` tool)
- `%LOCALAPPDATA%\mech\AGENTS.md` — global standing instructions
- `%LOCALAPPDATA%\mech\mcp.json` / `plugins.json` — external servers
- `<workspace>\AGENTS.md`, `.mech/rules.md` — project instructions
- `<workspace>\.mech\mcp.json` / `.mech\plugins.json` — per-project externals
