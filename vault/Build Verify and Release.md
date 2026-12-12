---
tags: [mech, build, testing]
---

# Build, Verify and Release

## Build the app

```
./build.ps1            # from MechGo/
```

- Wails v2 (`~/go/bin/wails.exe build -skipbindings`) is **required** —
  only `wails build` produces a working window. A plain `go build`
  binary shows an Error window; that file is deleted on purpose.
- The script stops any running `mech` (it locks its own exe), builds,
  and copies the result to the one canonical path: `MechGo\mech.exe`.
- `CGO_ENABLED=0`, GUI-subsystem binary, no console window, no C
  toolchain. The frontend (`desktop/frontend/dist`) embeds via Wails —
  there is no frontend build step and no `node_modules`.
- Headless: `mech.exe -headless -addr 127.0.0.1:8765` serves the same UI
  over HTTP (used by the verify rig and smoke tests).

## Go tests

```
go test ./...          # package mech + desktop (no test files)
```

Hermetic by construction: `TestMain` redirects the profile dir to a temp
folder so test runs can never clobber the operator's real settings/keys.
`useTempStore(t)` re-points it per test. The fake runtime
(`fake_test.go`) drives the app without a provider;
`live_test`/`wire_test` pin protocol shapes against a stub server.
New subsystems ship with tests in `*_test.go` beside them
(`harness_test.go` for memory/rules/snapshots, `mcp_test.go` /
`plugins_test.go` — the latter re-execute the test binary as a fake
stdio server, so no fixture processes are needed).

## Browser verify

```
cd desktop && node verify.js            # self-contained (default)
node verify.js http://127.0.0.1:8770/   # against a running instance
node cmdcheck.js http://127.0.0.1:8770/ # drive all slash commands
```

`verify.js` spawns a stub OpenAI-compatible provider plus a headless
mech with a throwaway profile, then drives the real frontend in
headless Chromium via CDP: settings/seasonal themes, Ctrl+C copy
semantics, the built-ins dropdown, the live approval gate from a real
tool proposal, write previews, picker draft/apply, workspace switching,
no console errors, and no horizontal overflow at 420/900/1440px. Report
lands in `verify-report.json`, screenshots in `desktop/shots/`
(`season-*.png` are the seasonal captures). Note: a cold `go run` spawn
from Node can take ~2 minutes on this machine — the harness polls
startup for up to ~200s; the compiled binary starts instantly.

## Release checklist

1. `go test ./...` green
2. `node desktop/verify.js` — ALL PASS, 0 console errors
3. `./build.ps1` — `mech.exe` timestamp updated
4. Smoke the exe headless: `/api/state` shows the expected tools/commands
5. Launch `mech.exe` and eyeball the window

## Profiles worth knowing

- Settings/profile data: `%LOCALAPPDATA%\mech\` (settings, memory,
  keys, model cache, snapshots, mcp.json, plugins.json)
- Test profiles: always temp dirs — never point a test at the real one.
- Workspace sandbox default: `~/Mech/Sandbox`
