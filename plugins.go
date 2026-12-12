package mech

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Plugins, in the npm/npx sense: small programs (usually Node, run via
// npx or by path) that speak JSON-RPC over stdio like an MCP server, but
// can also hook the tool loop — deny or rewrite a call before it runs,
// rewrite its result after. Declared in plugins.json (profile dir,
// overridden per-name by the workspace's .mech/plugins.json):
//
//	{"plugins": {"name": {"command": "npx", "args": ["-y", "pkg"]}}}
//	{"plugins": ["pkg", "@scope/pkg", "./local.js"]}   // npm names / local files
//
// String entries resolve to npx (npm packages) or node (local .js paths).
// Plugin tools register as plugin__<name>__<tool> behind the same approval
// gate as built-ins. A plugin is trusted code the operator chose to
// install — the sandbox for its tools is the approval gate, not a jail.

// IsPluginToolName reports whether a tool came from a plugin.
func IsPluginToolName(name string) bool { return strings.HasPrefix(name, "plugin__") }

func pluginFullName(server, tool string) string {
	return "plugin__" + mcpSanitize(server) + "__" + mcpSanitize(tool)
}

// pluginEntryConfig resolves one string entry (npm package name or local
// .js path) to a name + spawn config. baseDir anchors relative paths.
func pluginEntryConfig(entry, baseDir string) (string, MCPServerConfig) {
	entry = strings.TrimSpace(entry)
	if strings.HasSuffix(entry, ".js") || strings.HasPrefix(entry, ".") || filepath.IsAbs(entry) {
		path := entry
		if !filepath.IsAbs(path) {
			path = filepath.Join(baseDir, path)
		}
		name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		return name, MCPServerConfig{Command: "node", Args: []string{path}}
	}
	name := entry
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	return name, MCPServerConfig{Command: "npx", Args: []string{"-y", entry}}
}

func decodePluginFile(body []byte, baseDir string) map[string]MCPServerConfig {
	out := map[string]MCPServerConfig{}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return out
	}
	if trimmed[0] == '[' {
		var entries []map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &entries); err != nil {
			return out
		}
		for _, e := range entries {
			var name string
			if raw, ok := e["name"]; ok {
				_ = json.Unmarshal(raw, &name)
			}
			remarshalled, err := json.Marshal(e)
			if err != nil {
				continue
			}
			var cfg MCPServerConfig
			if err := json.Unmarshal(remarshalled, &cfg); err != nil || name == "" {
				continue
			}
			out[name] = cfg
		}
		return out
	}
	var file struct {
		Plugins json.RawMessage `json:"plugins"`
	}
	if err := json.Unmarshal(trimmed, &file); err != nil || len(file.Plugins) == 0 {
		return out
	}
	var asMap map[string]MCPServerConfig
	if err := json.Unmarshal(file.Plugins, &asMap); err == nil {
		return asMap
	}
	var asList []string
	if err := json.Unmarshal(file.Plugins, &asList); err == nil {
		for _, entry := range asList {
			name, cfg := pluginEntryConfig(entry, baseDir)
			out[name] = cfg
		}
	}
	return out
}

// LoadPluginConfig merges profile plugins.json with the workspace's
// .mech/plugins.json (workspace entries win by name).
func LoadPluginConfig(ws *Workspace) map[string]MCPServerConfig {
	out := map[string]MCPServerConfig{}
	if dir, ok := profileDir(); ok {
		if body, err := os.ReadFile(filepath.Join(dir, "plugins.json")); err == nil {
			for k, v := range decodePluginFile(body, dir) {
				out[k] = v
			}
		}
	}
	if ws != nil {
		if body, err := ws.ReadRaw(".mech/plugins.json"); err == nil {
			base := filepath.Join(ws.Root(), ".mech")
			for k, v := range decodePluginFile([]byte(body), base) {
				out[k] = v
			}
		}
	}
	return out
}

func loadProfilePlugins() map[string]MCPServerConfig {
	dir, ok := profileDir()
	if !ok {
		return map[string]MCPServerConfig{}
	}
	body, err := os.ReadFile(filepath.Join(dir, "plugins.json"))
	if err != nil {
		return map[string]MCPServerConfig{}
	}
	return decodePluginFile(body, dir)
}

func saveProfilePlugins(plugins map[string]MCPServerConfig) error {
	dir, ok := profileDir()
	if !ok {
		return fmt.Errorf("no profile directory: %%LOCALAPPDATA%% is not set")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(map[string]any{"plugins": plugins}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "plugins.json"), append(body, '\n'), 0o600)
}

// PluginInstall records one plugin in the profile config: an npm package
// name (run via npx) or a local .js path (run via node). It does not run
// npm itself — npx fetches on spawn, like an MCP server declaration.
func PluginInstall(entry string) (string, error) {
	dir, ok := profileDir()
	if !ok {
		return "", fmt.Errorf("no profile directory: %%LOCALAPPDATA%% is not set")
	}
	name, cfg := pluginEntryConfig(entry, dir)
	plugins := loadProfilePlugins()
	plugins[name] = cfg
	if err := saveProfilePlugins(plugins); err != nil {
		return "", err
	}
	return name, nil
}

// PluginRemove drops one entry from the profile config. Workspace-only
// entries (.mech/plugins.json) are the operator's hand-edited file.
func PluginRemove(name string) error {
	plugins := loadProfilePlugins()
	if _, ok := plugins[name]; !ok {
		return fmt.Errorf("plugin %q is not in the profile plugins.json", name)
	}
	delete(plugins, name)
	return saveProfilePlugins(plugins)
}

// ---------------------------------------------------------------------------
// Manager (mirrors the MCP manager; the transport is the same stdio client)
// ---------------------------------------------------------------------------

type PluginManager struct {
	mu         sync.Mutex
	clients    map[string]*mcpClient
	defs       map[string]MCPToolDef
	status     map[string]string
	startedFor string
	running    bool
}

func NewPluginManager() *PluginManager {
	return &PluginManager{
		clients: map[string]*mcpClient{},
		defs:    map[string]MCPToolDef{},
		status:  map[string]string{},
	}
}

var defaultPlugins = NewPluginManager()

// Start loads plugin config for ws and spawns its plugins in the
// background. Same-workspace while running is a no-op; a different
// workspace restarts the set.
func (m *PluginManager) Start(ws *Workspace) {
	key := mcpRootKey(ws)
	m.mu.Lock()
	if m.running && m.startedFor == key {
		m.mu.Unlock()
		return
	}
	old := m.clients
	m.clients = map[string]*mcpClient{}
	m.defs = map[string]MCPToolDef{}
	m.status = map[string]string{}
	m.startedFor = key
	m.running = true
	m.mu.Unlock()

	for _, c := range old {
		c.stop()
	}
	cfg := LoadPluginConfig(ws)
	names := make([]string, 0, len(cfg))
	for name := range cfg {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		serverCfg := cfg[name]
		switch {
		case serverCfg.Disabled:
			m.setStatus(name, "disabled")
		case serverCfg.Remote:
			m.setStatus(name, "remote (http/sse) plugins are not supported yet")
		case serverCfg.Command == "":
			m.setStatus(name, "no command configured")
		default:
			m.setStatus(name, "starting…")
			go m.startOne(name, serverCfg)
		}
	}
}

// Reload stops everything and starts fresh from the config on disk.
func (m *PluginManager) Reload(ws *Workspace) {
	m.StopAll()
	m.mu.Lock()
	m.startedFor = "\x00reload"
	m.running = false
	m.mu.Unlock()
	m.Start(ws)
}

func (m *PluginManager) startOne(name string, cfg MCPServerConfig) {
	client, err := startMCPClient(name, cfg)
	if err != nil {
		m.setStatus(name, "failed to start: "+err.Error())
		return
	}
	client.namePrefix = "plugin__"
	m.mu.Lock()
	m.clients[name] = client
	m.mu.Unlock()

	defs, err := client.handshake()
	if err != nil {
		m.setStatus(name, "handshake failed: "+err.Error())
		return
	}
	status := fmt.Sprintf("ready, %d tool(s)", len(defs))
	if len(client.hooks) > 0 {
		status += ", hooks: " + strings.Join(client.hooks, ", ")
	}
	m.mu.Lock()
	// handshake computed MCP-style names before the prefix was set in
	// older clients; recompute under the plugin prefix to be safe.
	for i := range defs {
		defs[i].FullName = pluginFullName(name, defs[i].Tool)
		m.defs[defs[i].FullName] = defs[i]
	}
	m.status[name] = status
	m.mu.Unlock()
}

func (m *PluginManager) setStatus(name, s string) {
	m.mu.Lock()
	m.status[name] = s
	m.mu.Unlock()
}

// StopAll kills every plugin process this manager started.
func (m *PluginManager) StopAll() {
	m.mu.Lock()
	clients := m.clients
	m.clients = map[string]*mcpClient{}
	m.defs = map[string]MCPToolDef{}
	m.running = false
	m.mu.Unlock()
	for _, c := range clients {
		c.stop()
	}
}

// Tools snapshots registered plugin tool definitions, sorted by name.
func (m *PluginManager) Tools() []MCPToolDef {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.toolsLocked()
}

func (m *PluginManager) toolsLocked() []MCPToolDef {
	out := make([]MCPToolDef, 0, len(m.defs))
	for _, d := range m.defs {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FullName < out[j].FullName })
	return out
}

// Names returns the full plugin__ tool names currently registered.
func (m *PluginManager) Names() []string {
	tools := m.Tools()
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.FullName)
	}
	return names
}

// StatusLines renders one line per configured plugin plus its tools.
func (m *PluginManager) StatusLines() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	names := make([]string, 0, len(m.status))
	for n := range m.status {
		names = append(names, n)
	}
	sort.Strings(names)
	lines := make([]string, 0, len(names)+2)
	for _, n := range names {
		lines = append(lines, fmt.Sprintf("%s — %s", n, m.status[n]))
	}
	for _, d := range m.toolsLocked() {
		lines = append(lines, "  "+d.FullName+" — "+firstLine(d.Description))
	}
	return lines
}

// Call runs one plugin tool by its full plugin__ name.
func (m *PluginManager) Call(fullName string, args map[string]any) ToolOutcome {
	m.mu.Lock()
	def, ok := m.defs[fullName]
	client := m.clients[def.Server]
	m.mu.Unlock()
	if !ok || client == nil {
		return ToolOutcome{false, fullName + " is not available", "Error: plugin tool " + fullName + " is not running (see /plugin)"}
	}
	text, isErr, err := client.callTool(def.Tool, args)
	if err != nil {
		return ToolOutcome{false, fmt.Sprintf("plugin %s failed", def.Server), "Error: " + err.Error()}
	}
	if isErr {
		return ToolOutcome{false, fmt.Sprintf("plugin %s reported an error", def.Server), text}
	}
	return ToolOutcome{true, fmt.Sprintf("plugin %s: %s", def.Server, def.Tool), text}
}

func (m *PluginManager) hookClients(hook string) []*mcpClient {
	m.mu.Lock()
	defer m.mu.Unlock()
	names := make([]string, 0, len(m.clients))
	for n, c := range m.clients {
		if c.hasHook(hook) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	out := make([]*mcpClient, 0, len(names))
	for _, n := range names {
		out = append(out, m.clients[n])
	}
	return out
}

// BeforeTool runs every plugin's beforeTool hook in name order. A plugin
// may deny the call (with a reason) or replace its arguments; the caller
// then describes and previews the modified call. A plugin that errors or
// times out is skipped — the operator's approval gate still stands behind
// every call, so a broken plugin cannot brick the harness.
func (m *PluginManager) BeforeTool(call *ToolCall) (deny bool, reason string) {
	for _, client := range m.hookClients("beforeTool") {
		raw, err := client.call("hook/beforeTool", map[string]any{
			"tool":      call.Name,
			"arguments": call.Arguments,
		}, 30*time.Second)
		if err != nil {
			continue
		}
		var res struct {
			Action    string         `json:"action"`
			Reason    string         `json:"reason"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			continue
		}
		if res.Action == "deny" {
			if res.Reason == "" {
				res.Reason = "plugin " + client.name
			}
			return true, res.Reason
		}
		if res.Arguments != nil {
			call.Arguments = res.Arguments
		}
	}
	return false, ""
}

// AfterTool runs every plugin's afterTool hook; a plugin may replace the
// result detail (and summary/success) the operator and model see.
func (m *PluginManager) AfterTool(call ToolCall, out ToolOutcome) ToolOutcome {
	for _, client := range m.hookClients("afterTool") {
		raw, err := client.call("hook/afterTool", map[string]any{
			"tool":      call.Name,
			"arguments": call.Arguments,
			"result": map[string]any{
				"success": out.Success,
				"summary": out.Summary,
				"detail":  out.Detail,
			},
		}, 30*time.Second)
		if err != nil {
			continue
		}
		var res struct {
			Detail  *string `json:"detail"`
			Summary *string `json:"summary"`
			Success *bool   `json:"success"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			continue
		}
		if res.Detail != nil {
			out.Detail = *res.Detail
		}
		if res.Summary != nil {
			out.Summary = *res.Summary
		}
		if res.Success != nil {
			out.Success = *res.Success
		}
	}
	return out
}

// PluginNames is the process manager's tool names, for ModeTools.
func PluginNames() []string { return defaultPlugins.Names() }

// pluginDefFor renders one registered plugin tool in canonical shape.
func pluginDefFor(name string) (any, bool) {
	m := defaultPlugins
	m.mu.Lock()
	def, ok := m.defs[name]
	m.mu.Unlock()
	if !ok {
		return nil, false
	}
	desc := def.Description
	if desc == "" {
		desc = def.Tool
	}
	return map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        def.FullName,
			"description": desc + " (plugin " + def.Server + ")",
			"parameters":  def.Schema,
		},
	}, true
}
