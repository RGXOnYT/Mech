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

`html[data-season]` (winter / christmas / spring / summer / autumn, plus
the Dec 24–27 Christmas override) recolours the lamp and tints the void,
scrims keep prose readable over bright scenes, and the **pixel-art
backdrop** (`#seasonBg`, a 320×180 canvas drawn in `app.js` and stretched
with `image-rendering: pixelated`) sits behind the glass while the hex
cube field (`#field`) steps aside. Panels/menus/drawer wear the season
too via `--panel-bg` + accent-edge borders. Settings → Appearance
toggles it (on by default) and the Season picker forces a preview;
`?season=spring|off` previews via URL for screenshots. See
[[Sessions Memory and Rules]] for the Go-side persistence.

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
| `#seasonBg` | seasonal pixel-art scenes: snow/pines/cabin, cabin interior at Christmas, sakura+torii+pagoda, beach, maples — stepped ~9fps like real pixel art |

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
