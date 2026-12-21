---
tags: [mech, frontend]
---

# Frontend — the Wails UI

Location: `desktop/frontend/dist/` — `index.html`, `styles.css`, `app.js`,
plus `ZOOMIN_AT_MACH_5.mp3` (background music). No build step, no
node_modules: Wails embeds the folder verbatim, and `-headless` serves the
same files over HTTP (that's how `verify.js` drives it).

## Design language

A smoked-glass instrument window: near-black ink, one accent lamp,
monospace for every machine-produced value, hairline borders, no blur on
the main window (the animated sky behind it repaints at ~30fps, which
invalidates backdrops — measured 3× frame cost). Dialogs do blur; their
backdrop is frozen. Tokens live in `:root` in `styles.css`; light theme
redefines them under `html[data-theme="light"]`.

## Seasonal theming

`html[data-season]` carries one of twenty-two themes: `winter`,
`spring`, `summer`, `autumn`, `newyear`, `orthodoxxmas`, `lunarnewyear`,
`valentines`, `stpatrick`, `aprilfools`, `easter`, `cincodemayo`,
`europeday`, `childrensday`, `july4`, `chessday`, `obon`, `memorial911`,
`halloween`, `stnicholas`, `christmaseve` and `christmas`. `seasonForDate`
in `app.js` picks the theme in calendar order (Christmas Eve Dec 24,
Christmas Dec 25–27, New Year Dec 31 & Jan 1, Orthodox Christmas Jan 7,
Lunar New Year from the 2020–2048 table, movable Easter via computus,
fixed observances, Obon Aug 13–16, then meteorological seasons as the
fallback). `memorial911` is intentionally subdued — slate tint, deeper
scrims and no titlebar ornament.

`html[data-season]` recolours the lamp and tints the void, scrims keep
prose readable over bright scenes, and the **pixel-art backdrop**
(`#seasonBg`, a 320×180 canvas drawn in `app.js` and stretched with
`image-rendering: pixelated`) sits behind the glass while the hex cube
field (`#field`) steps aside. Panels/menus/drawer wear the season too via
`--panel-bg` + accent-edge borders. Settings → Appearance toggles it (on
by default) and the Season picker forces any of the themes; `?season=spring`
or `?season=off` previews via URL for screenshots. See
[[Sessions Memory and Rules]] for the Go-side persistence; `Clamp` in
`settings.go` accepts the same key list plus `auto`.

## Rendering model

- Poll `/api/state` every 250ms; render from one snapshot value.
- `setHTML` caches innerHTML strings per node — unchanged content is
  never rebuilt, so polls can't steal clicks or text selections.
- The snapshot carries only the active session's transcript.
- Markdown rendering is hand-rolled and sanitized (nothing raw from the
  model reaches the page); code blocks get a Copy button.
- Ctrl+C copies a highlight when one exists and only stops a run when
  nothing is highlighted — see [[Tools and Sandbox]] for the gate side.

## Canvases

| Canvas | What |
|---|---|
| `#sky` | fixed starfield behind the window (round stars, occasional meteor in the margins) |
| `#field` | in-glass hex-cube hologram + dot field + scan sweep (steps aside in a season) |
| `#seasonBg` | 22 seasonal pixel-art scenes (four seasons plus holiday/observance calendar), stepped ~9fps like real pixel art: revamped winter aurora cabin, Christmas cabin interior, sakura pond + torii, beach + lighthouse, maples + hay bale, plus bespoke scenes per theme |

## Overlays

Model picker, Settings, Skills picker + manager, approvals policy,
question, sessions switcher, search, help, key prompt, workspace,
confirm, speed test, first-run setup — all `.panel` dialogs over a
scrim, driven by `body[data-overlay]`. Settings has two explicit
columns (Appearance+Context | Music+Sandbox+Skills) so short sections
don't strand row-height gaps; selects are themed (custom chevron +
`color-scheme` so the native popup follows the theme); the built-in
skills list is bundled behind one dropdown button (see
[[Subagents and Skills]]).

Keyboard: Ctrl+K picker, Ctrl+L / `/` slash completion in the composer,
Ctrl+F search, Ctrl+Y/N approve/deny, Ctrl+M mute, F11 fullscreen.
Full list in `desktop/README.md`.
