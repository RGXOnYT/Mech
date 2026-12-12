---
tags: [mech, sessions, memory]
---

# Sessions, Memory and Rules

## Sessions and the workbench

Tabs are sessions (`session.go`): transcript, draft, attachments, mode,
skill, goal/style/rules/autonomy/budget, token usage, pinned rows,
pending approvals/questions. The workbench (which tabs exist, which is
active, drafts) is saved on every change and on shutdown, so a crash or
a normal quit reopens the same window — see `RestoreWorkbench` and the
shutdown path in `desktop/app.go`. Saved conversations can be resumed,
forked, exported (`/resume`, `/fork`, `/export`, saved-session list in
the switcher). Closing a tab with unsent text asks twice; drafts survive
reloads because they're part of the session record.

One run per session: a second prompt while busy is refused in the
composer (text stays typed) instead of echoing a prompt that can never
start. A 429 cooldown likewise refuses at the composer.

## Prompt dressing (`promptWithGoal`, commands.go)

What the model reads is assembled per submit, in this order:

1. Session goal (`/goal`)
2. Project rules — session-pinned copy if `/rules` loaded one, else
   auto-loaded standing instructions (below)
3. Long-term memory (`memory.md`, capped 8000 runes)
4. Style (`/style`) and autonomy (`/autonomy` low/medium/high)
5. Selected skill's instructions (see [[Subagents and Skills]])

The transcript still shows the operator's line alone — dressing is
invisible plumbing, not fake user text.

## Standing instructions (auto-loaded, OpenCode-style)

`projectRules()` concatenates, lowest precedence first:

- Global: `%LOCALAPPDATA%\mech\AGENTS.md`
- Workspace: `AGENTS.md`, `.mech/rules.md`, `MECH_RULES.md`, `.mechrules`
  (all that exist, capped 12000 runes, read through the sandbox)

`/rules` pins whatever it finds into the session; switching workspace
clears the pin so the new project's files take over. This replaced the
old behavior where rules did nothing until manually loaded per session.

## Long-term memory (Hermes-style)

`memory.md` in the profile dir (`memory.go`): one bullet per fact,
deduped on exact match, 1000-rune cap per entry, injected into every
prompt under "Long-term memory:". Three ways in:

- `/memory` — view · `/memory add <fact>` · `/memory clear`
- The `remember` tool mid-run (approval-gated, like every tool)
- Editing the file by hand — it is just markdown

## Context budget

Auto-compression (`compression` settings) drops older turns before a
request when the window runs low: token floor for ≥200k windows,
percentage reserves below that. The token/context meters in the sidebar
show live usage vs the model's window (`ContextWindowFor`, overridden by
provider-reported windows from the model catalog).

## Settings persistence

`%LOCALAPPDATA%\mech\settings.json` (`settings.go`): workspace, theme/
accent/font/compact/layout, seasonal toggle + override, music,
compression thresholds, custom skills, last provider/model/effort.
Versioned normalization fills defaults for old files (v2 made seasonal
themes on-by-default without resurrecting an explicit off). Corrupt
settings are ignored rather than blocking startup. Keys are *not* here —
they're DPAPI-sealed in the keystore (`keystore.go`).
