# Mech

Credits of the songs to: @Li2ium.Lith2ium And @aakairoo

LINK TO SERVER AFTER FULL RELEASE!


A clean, lightweight AI agent harness. Hybrid build: an **Electron** front end
(starfall intro + chat UI) over a **pure-stdlib Python** agent backend.

Inspired by the breadth of hermes-agent, trimmed to the essentials.

## The intro

On launch one of two intro songs plays (50/50), each with its own atmosphere:

- **intro1 \u2014 blue:** blue starfall; the title flashes blue/white every 0.33s,
  swapping font on each flash (11-font rotation); a uniform **pulse fires on every
  beat** (WebAudio beat detection on the track).
- **intro2 \u2014 gray:** gray starfall; static title; a single pulse at **7.80s**,
  then every **2.7s**.

Click anywhere, or press **Enter/Space**, to trigger the **DJ-muffle transition**:
a WebAudio low-pass sweep + fade to black, a ~1s pause, then the main screen \u2014
where the chosen track **restarts from 0**.

_Dev note:_ press **1** / **2** to switch environments live. Switching
intro1 \u2192 intro2 keeps the text blue until the next pulse, then it turns gray.

## Layout

```
Mech/
\u251c\u2500 app/            Electron front end (main process + renderer)
\u2502  \u251c\u2500 main.js      spawns the python backend, bridges chat over IPC
\u2502  \u251c\u2500 preload.js   safe window.mech bridge
\u2502  \u2514\u2500 renderer/    intro.* (starfall) + main.* (chat)
\u251c\u2500 backend/        Python agent (stdlib only)
\u2502  \u251c\u2500 server.py    /health + /chat HTTP server
\u2502  \u2514\u2500 mech/        agent, providers, config, tools/, mcp/ (stub)
\u251c\u2500 Assets/         intro1.mp3, intro2.mp3, mech.png, info.txt
\u2514\u2500 config.json     provider + behaviour
```

## Providers

Set `provider` in `config.json` to one of:

- `proxy`   — any OpenAI-compatible base_url (e.g. a local proxy)
- `api_key` — cloud OpenAI-compatible endpoint with a key

## Tools

Built in: `read_file`, `write_file`, `list_dir`, `run_command`, `web_search`,
`web_fetch`. Add more by dropping a module in `backend/mech/tools/` and using the
`@register(...)` decorator \u2014 it's auto-discovered.

MCP: a clean seam exists (`backend/mech/mcp/`) but is **not wired in v1**.

## Run

```bash
cd app
npm install        # installs electron
npm start          # launches Mech (spawns the python backend automatically)
```

Requires Python 3.9+ on PATH.
