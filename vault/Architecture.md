---
tags: [mech, architecture]
---

# Architecture

```mermaid
flowchart LR
  UI[Wails window<br/>frontend/dist] -->|POST /api/act| API[desktop/app.go]
  API --> APP[App state machine<br/>app.go]
  APP --> HOST[Host pump<br/>host.go]
  HOST --> RT[Runtime seam]
  RT --> LIVE[LiveRuntime<br/>provider + tools]
  RT --> OFF[Offline runtime]
  LIVE -->|tool propose| GATE[Approval gate]
  GATE -->|approved| EXEC[ExecuteTool<br/>toolbridge.go]
  EXEC --> WS[Workspace sandbox<br/>tools.go]
  APP -->|Snapshot JSON<br/>poll 250ms| UI
```

## The runtime seam

`Runtime` (in `types.go`) is the one interface the app talks to. Two
implementations exist: `LiveRuntime` (`live.go`) — real provider streaming
via `wire.go`/`stream.go`, tool loop with `MaxToolRounds` (25), approval
awaiting, compression between rounds — and the offline placeholder
(`offline.go`) used when no provider is connected. A third, fake runtime
exists only in tests (`fake_test.go`). Swapping providers never touches
the app: PickRuntime chooses at boot.

## The loop

`LiveRuntime.run`: build job (system prompt per mode + tools + history +
followups) → stream → if tool calls: describe each, ask approval (policy
in `types.go`: Zero asks always, Balanced asks only risky, Full never,
Custom per-tool), snapshot mutated files (`snapshots.go`), execute,
feed the result back as a followup message. Denied/timed-out calls are
reported to the model as results, never retried silently; the run's
outcome (complete/denied/plan/ask) is tracked so a denial isn't later
reported as success.

## Security model (two walls)

1. **Approval gate** — the operator, via policy. Unknown tools are risky
   by default. Plugin `beforeTool` hooks can also deny/rewrite *before*
   the prompt is shown, so the preview matches what will run.
2. **Sandbox** — every model-supplied path goes through
   `Workspace.Resolve` (`tools.go`): components are inspected *before*
   joining (absolute/UNC/drive/`..`/device names refused), then the
   deepest existing ancestor is canonicalized (symlink-resolved) and must
   sit under the root. Tools cannot escape by construction.

Secrets never reach the model or logs: keys are DPAPI-sealed
(`keystore.go`), settings are plain JSON by design, and model-catalog
errors are unwrapped so a Gemini key in a URL can't leak into the UI.

## State and sync

The window holds no state: it polls `GET /api/state` every 250ms and
posts one action per modification. The snapshot carries only the active
session's transcript (shipping all of them made polling heavy), and the
frontend's `setHTML` cache leaves unchanged DOM alone so polls never
steal clicks or selections. A host goroutine (`host.go`) pumps runtime
events into the app under one lock; actions queue, never drop.

Sessions persist to disk and the workbench (tabs, drafts, settings) is
saved on every change and on shutdown, so a crash reopens exactly what
was on screen. See [[Sessions Memory and Rules]].

## Where things live

- Vocabulary (types, modes, policies): `types.go`
- Pure lookups (provider rows, labels): `providers.go`
- The sandbox and file tools: `tools.go`, `shell.go`, `search.go`, `web.go`
- The bridge to the model: `toolbridge.go`, `wire.go`, `stream.go`
- Presentation model for the GUI: `gui.go` (`Snapshot` + setters)
- Desktop shell + API: `desktop/main.go`, `desktop/app.go`
