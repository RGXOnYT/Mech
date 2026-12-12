---
tags: [mech, tools, security]
---

# Tools and Sandbox

## The surface

Files: `read_file`, `multi_read`, `write_file`, `edit_file`, `multi_edit`,
`list_files`, `dir`, `mass_delete`, `patch`, `format_file` ·
find: `search`, `grep`, `glob` · bookkeeping: `todo`, `questionnaire`,
`remember` · delegation: `subagent` · machine: `powershell`, `cmd`, `git`,
`clone_repo`, `open_app`, `close_app`, `process` · web/screen:
`websearch`, `fetch`, `http_request`, `screenshot` · dynamic:
MCP (`mcp__…`) and plugin (`plugin__…`) tools — see [[MCP and Plugins]].

Modes gate the surface (`types.go` `ModeTools`): Plan/Ask get none,
Review gets reads only, Research gets reads + web + todo/remember, Build
gets everything including dynamically registered tools. Subagents are
read-only unless the operator approved a writing delegation, and never nest.

Notes:
- `multi_edit`/`patch` are all-or-nothing: every hunk is verified before
  any file is written. A rejected patch changes nothing.
- `patch` applies unified diffs (create/delete/rename via `/dev/null`).
- `format_file` runs gofmt/prettier/ruff-or-black/rustfmt; a missing
  formatter is a named error, never a silent pass.
- `process` runs background commands (dev servers) with capped output
  tails; stdout+stderr share one buffer.
- `http_request` returns status + headers + body even on 4xx/5xx.
- Shell/git always ask (they're risky by policy), 2-minute limit,
  output captured and clipped for the transcript (the model still gets it all).

## The approval gate

Every call is proposed (`EvToolProposed`), described in one line
(`DescribeTool` in `toolbridge.go`), and previewed (writes/edits show the
actual diff) before anything runs. Policy (`types.go` `ApprovalPolicy`):

- **Zero** — ask every call (default for file changers)
- **Balanced** — only risky calls ask; reads auto-run
- **Full** — nothing asks
- **Custom** — per-tool ticks (unknown tools ask by default)

Denials, timeouts (60s) and plugin denies feed back as tool results the
model must continue from — never retried silently, and a denied run's
outcome can't be overwritten into a success.

## The sandbox

`Workspace.Resolve` (`tools.go`) is the security boundary:

1. Trim + normalize slashes; refuse empty, absolute, UNC, drive-letter.
2. Refuse `..` and reserved device names (`NUL`, `COM1`, …) per segment.
3. Join onto the root, canonicalize the deepest existing ancestor
   (symlink-resolved) and require it under the root — a symlinked parent
   can't smuggle a write out.

Writes are size-capped (`MaxFileBytes` 2MiB), reads page by line
(`MaxReadLines`), binary files are refused as text, `mass_delete` only
removes empty directories. `ClearSandbox` additionally refuses the home
directory, drive roots and system folders. See [[Architecture]] for the
two-walls picture (gate + jail).

## Snapshots

`write_file`/`edit_file`/`multi_edit`/`mass_delete`/`patch`/`format_file`
snapshot their targets first (`snapshots.go`, hook inside `ExecuteTool`
so subagent writes are covered). `/undo` restores newest-first;
`/snapshots` counts. Shell/git side effects are *not* captured — that
gap is documented in `/snapshots` output itself.
