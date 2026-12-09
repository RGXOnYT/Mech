# MechGo desktop

The Windows GUI for MechGo. The window is a Wails v2 shell around the real
`mech` package — the same app state machine, runtime, sessions, sandbox and
approval gate. The front end never holds its own state: it polls one JSON
snapshot and posts one action.

The terminal UI that used to live beside this is gone: the desktop app is the
product now, and there is one front end to keep working.

## Build

```
CGO_ENABLED=0 ~/go/bin/wails.exe build -skipbindings
```

Produces `build/bin/mech.exe` — a GUI-subsystem binary, no console window,
no C toolchain needed. `wails build` embeds `frontend/dist`, so there is no
frontend build step and no node_modules.

## Run

```
build/bin/mech.exe              # the window
build/bin/mech.exe -headless    # the same UI over http://127.0.0.1:8765
```

`MECH_MOCK=1` forces the fixture runtime, so the app is explorable with no
API key and no spend.

## Verify

```
MECH_MOCK=1 build/bin/mech.exe -headless -addr 127.0.0.1:8770 &
node verify.js http://127.0.0.1:8770/
```

44 checks drive the shipped front end in headless Chromium against the built
exe: the approval gate appearing from a real run, the write preview, the
slash commands, the picker draft and apply, the workspace switch, no console
errors, no horizontal overflow at 420/900/1440px. Screenshots land in
`shots/`.

`node cmdcheck.js http://127.0.0.1:8770/` runs all 13 slash commands against
the app and prints what each one changed.

## Keys

| | |
|---|---|
| Enter | send |
| Ctrl+J / Shift+Enter | newline |
| Ctrl+K | model, provider, effort |
| Ctrl+L | slash commands |
| Ctrl+F | search the transcript |
| Ctrl+/ or F1 | help |
| Ctrl+Y / Ctrl+N | approve / deny (deny wins while a call is pending) |
| Ctrl+C | stop the run (the Stop button does the same) |
| Ctrl+T | new session |
| Ctrl+W | close the session |
| Ctrl+M | mute / unmute the background music |
| F11 | native full screen |
| right-click a tab | rename or delete it |

## Approvals

The **approvals** button in the top bar says how much the app asks before a
tool runs, and opens the panel that changes it:

| mode | what asks |
|---|---|
| **Zero** | every call asks — the default for anything that changes files |
| **Balanced** | only the calls that change something ask; reads run on their own |
| **Full** | nothing asks |
| **Custom** | you tick the tools, one by one |

Ticking a tool in the list switches to Custom. Whatever the mode, a call that
ran without the operator says so in the transcript: "auto-approved (Balanced):
read_file". The panel is in the top bar because the policy is the one thing
you must be able to see at a glance.

## The tools

`read_file` `multi_read` `write_file` `edit_file` `multi_edit` `list_files`
`dir` `mass_delete` `search` `grep` `glob` `todo` `questionnaire` `subagent`
`powershell` `cmd` `git` `clone_repo` `open_app` `close_app` `websearch`
`fetch` `screenshot`

- `multi_read`, `multi_edit` and `mass_delete` do several files in one call.
  A multi-edit is all or nothing: every edit is checked before any file is
  written.
- `git` runs the usual subcommands (status, log, diff, add, commit, branch…).
  `clone_repo` clones into the workspace.
- `powershell` and `cmd` run in the workspace, with a two-minute limit and
  their output captured. They always ask.
- `websearch` and `fetch` need no key.
- `todo` keeps the agent's task list; it shows in the inspector.
- `questionnaire` asks *you* a question and waits for the answer. The question
  opens in its own panel with a toast, and the answer goes back to the run.
- `subagent` delegates. `kind` picks the flavour: `research`, `testing`,
  `debug`, `design`, `blitz` (quick, one round), `judge` (takes a screenshot
  of the screen and judges what is wrong with it), `vote` (several reviewers
  pick a winner) or `teams` (two teams, two approaches, your call).
  `count` runs several at once.

## Modes

Plan, Build, Ask, **Review** (reads and judges, changes nothing) and
**Research** (the workspace and the web, with sources). A mode that cannot
change anything is never offered the tools that would.

## Commands

`/goal` `/style` `/rules` `/autonomy` `/budget` `/tools` `/profile` `/theme`
`/layout` `/font` `/compact` `/templates` `/notes` `/compare` `/pin`
`/replay` `/history` `/export` `/fork` `/resume` `/rename` `/status`
`/keybinds` `/mode` `/effort` `/model` `/connect` `/keys` `/workspace`
`/new` `/close` `/clear` `/quit`

`/focus` was dropped: `/goal` already pins the objective.
`/new` was dropped: the tab strip has a button for it.

## Layout

- `main.go` — Wails entrypoint; `-headless` serves the same assets over HTTP.
- `app.go` — the JSON API (`/api/state`, `/api/act`, `/api/browse`).
- `frontend/dist/` — the front end: `index.html`, `styles.css`, `app.js`, plus
  `ZOOMIN_AT_MACH_5.mp3`, the background track (embedded by `go:embed`).
- `../gui.go` — the app's GUI surface: `Snapshot()` plus the setters the
  mouse needs.
- `../host.go` — the runtime host shared with the app.

## Notes

- The poll runs every 250ms. Content that has not changed is not rebuilt:
  replacing a row under the pointer swallows the click.
- The snapshot carries the active session's transcript only, and a tool's
  output is clipped in the transcript (the model still gets all of it). Both
  keep the poll small; a heavy transcript used to make tab switching feel
  broken.
- Actions are queued, never dropped. A dropped action is a lost command.
- `/help`, `/model`, `/connect`, `/workspace` and `/quit` are handled by the
  window, not the app — the app's own versions open the window's panels.
- The model's answers are rendered as Markdown: headings, code fences, lists,
  quotes, bold, italic and links. Nothing raw from the model reaches the page.
- The composer has no length cap. The counter shows how many characters are
  in it.
- F11 toggles native full screen. Leaving it re-applies the window size, so
  the WebView re-measures and the composer does not end up off screen.
- The workspace is the tool sandbox root. `/workspace <path>` or the ⌂ button
  moves it; the runtime's pointer moves with it. The chosen folder is saved to
  `%LOCALAPPDATA%\mech\settings.json` and reopened on the next launch (a folder
  that has since been deleted falls back to the working directory).
- The ♪ button in the top bar mutes the background track (volume 0.3, looping);
  Ctrl+M does the same and the choice is kept in `localStorage`. Browsers hold
  autoplay back until a gesture, so the track starts on the first click or
  keypress — a missing mp3 hides the button instead of leaving it dead.
- A provider 429 is retried once (only when `Retry-After` is short), named in
  the transcript with the provider's own sentence, and followed by a cooldown
  so the next Enter is refused in the composer instead of spending another
  request. A second prompt while a run is live is refused the same way, and the
  text stays in the composer.
- A low balance is handled rather than hidden: the provider says how many
  tokens it can afford, and the request asks for exactly that. A reply that
  comes back empty is retried with a smaller budget, and a provider that says
  another request is still in flight is waited out.
- The model may call the tools listed above. Every call waits for an
  approval, unless the policy says it need not; the approval band shows the
  file and the change for a write or an edit. `subagent` delegates an
  investigation: by default it may only read, and with `write` it may also
  create and edit files — one approval covers the delegation either way, and
  the sandbox still bounds every path it touches. `/tools` lists the surface.