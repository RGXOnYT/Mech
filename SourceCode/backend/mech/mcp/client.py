"""MCP client \u2014 STUB.

The architecture leaves a clean seam for Model Context Protocol servers so Mech
can pull in external tools/resources. v1 ships without a live implementation
(per scope: \"everything except the mcps\"). Wiring this up later means:

  1. read mcp.servers from config.json
  2. spawn/connect each server (stdio or SSE)
  3. list their tools and register() each into mech.tools.registry
  4. proxy tool calls through to the owning server

Keeping the stub here means enabling MCP is purely additive \u2014 no refactor.
"""


def load_servers(config):
    """Return configured MCP servers. v1: returns [] unless mcp.enabled is True."""
    mcp = (config or {}).get("mcp", {})
    if not mcp.get("enabled"):
        return []
    # v2: actually connect. For now, surface what's configured without connecting.
    return list(mcp.get("servers", []))


def register_all(config):
    """Hook the agent calls on startup. No-op in v1."""
    servers = load_servers(config)
    if servers:
        print(f"[mcp] {len(servers)} server(s) configured but MCP is not yet wired (v2).")
    return 0
