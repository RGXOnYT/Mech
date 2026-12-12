---
tags: [mech, mcp, plugins]
---

# MCP and Plugins

Two external-tool systems share one stdio JSON-RPC transport
(`mcpClient` in `mcp.go`), but they are different products:

- **MCP servers** contribute tools only. This is the standard protocol —
  any MCP server (filesystem, fetch, databases…) works.
- **Plugins** contribute tools *and hooks*: deny or rewrite a tool call
  before it runs, rewrite its result after. Plugins are the npm/npx
  story: `/plugin install <npm-name>` records an `npx -y` entry.

## Configuration

Profile `%LOCALAPPDATA%\mech\mcp.json` / `plugins.json`, overridden
per-name by `<workspace>\.mech\mcp.json` / `.mech\plugins.json`.
Accepted shapes (both files):

```json
{ "mcpServers": { "files": { "command": "npx", "args": ["-y", "@modelcontextprotocol/server-filesystem", "C:\\work"] } } }
{ "mcp_servers": { "x": { "command": ["node", "srv.js"], "env": { "K": "V" } } } }
{ "plugins": ["some-npm-plugin", "@scope/pkg", "./local.js"] }
```

`command` may be a string or an array (first element becomes the
command, rest prepend `args`). `env`/`environment`, `disabled`/
`enabled:false`, and `timeout` (seconds per call) are honored. Remote
(`type: remote/http/sse`) entries are recognized and reported as
unsupported, not spawned. Invalid files are skipped, never fatal.

String plugin entries resolve at load: npm names → `npx -y <name>`,
local `.js` paths → `node <abs path>` (relative to the config file).

## Registration and naming

Servers spawn in the background at runtime creation, on workspace
switch, and are ensured at every run start. After `initialize` +
`tools/list`, tools register as `mcp__<server>__<tool>` /
`plugin__<server>__<tool>` (sanitized), are offered in Build mode
(plugins also in Research for MCP only from the static list — plugins
are Build-only), and are advertised in canonical shape so all three
wire protocols translate them. `/mcp` and `/plugin` list status + tools;
`reload` respawns the set. Processes are killed on runtime close.

## Hooks (plugins only)

Advertise `capabilities.hooks: ["beforeTool", "afterTool"]` in the
initialize result:

- `hook/beforeTool` `{tool, arguments}` → `{action:"allow"|"deny", reason?, arguments?}`
  runs **before** the approval prompt in `LiveRuntime.run`, so a rewrite
  is what the operator previews and approves. Deny feeds back to the
  model like an operator denial.
- `hook/afterTool` `{tool, arguments, result:{success,summary,detail}}`
  → `{detail?, summary?, success?}` rewrites what transcript + model see.

Hook errors/timeouts fail **open** (skipped) — the approval gate behind
them means a broken plugin can't brick the run. Hooks do not fire inside
subagent loops (v1).

## Commands

- `/mcp` — status + tools · `/mcp reload`
- `/plugin` — status + tools · `/plugin install <npm-name|./path.js>`
- `/plugin remove <name>` · `/plugin reload`

A worked zero-dependency example lives at `examples/plugin-echo/`
(Node stdlib only; speaks the whole protocol including both hooks).

## Security note

MCP servers and plugins are operator-installed code running as the user.
Mech gates their *tools* through approval like built-ins (unknown names
are risky by default), but a server process itself has whatever access
its command line grants it. Only install packages you'd run yourself.
