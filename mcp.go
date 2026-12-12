package mech

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// MCP client support, in the Hermes/OpenCode shape: external tool servers
// are declared in mcp.json (profile dir, overridden per-name by the
// workspace's .mech/mcp.json), spawned over stdio, and their tools are
// registered dynamically as mcp__<server>__<tool> alongside the built-ins.
// The approval gate treats them like any other tool: unknown names are
// risky by default, so they ask unless the operator allows them.

// MCPServerConfig is one server declaration. Command may be a string
// ("npx") or an array (["npx", "-y", "pkg"]) — both spellings exist in the
// wild; Args are prepended by array form. Env merges over the process env.
type MCPServerConfig struct {
	Command  string            `json:"command"`
	Args     []string          `json:"args,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	Disabled bool              `json:"disabled,omitempty"`
	Timeout  int               `json:"timeout,omitempty"` // seconds per call; 0 = 120
	Remote   bool              `json:"-"`                 // http/sse servers: recognized, not yet spoken
}

func (c *MCPServerConfig) UnmarshalJSON(data []byte) error {
	var raw struct {
		Command     json.RawMessage   `json:"command"`
		Args        []string          `json:"args"`
		Env         map[string]string `json:"env"`
		Environment map[string]string `json:"environment"`
		Disabled    bool              `json:"disabled"`
		Enabled     *bool             `json:"enabled"`
		Timeout     int               `json:"timeout"`
		Type        string            `json:"type"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	c.Remote = raw.Type == "remote" || raw.Type == "http" || raw.Type == "sse"
	c.Args = raw.Args
	c.Env = raw.Env
	if c.Env == nil {
		c.Env = raw.Environment
	}
	c.Timeout = raw.Timeout
	c.Disabled = raw.Disabled || (raw.Enabled != nil && !*raw.Enabled)
	if len(raw.Command) > 0 {
		var cmd string
		if err := json.Unmarshal(raw.Command, &cmd); err == nil {
			c.Command = cmd
		} else {
			var arr []string
			if err := json.Unmarshal(raw.Command, &arr); err != nil {
				return fmt.Errorf("command must be a string or array")
			}
			if len(arr) > 0 {
				c.Command = arr[0]
				c.Args = append(arr[1:], raw.Args...)
			}
		}
	}
	return nil
}

type mcpConfigFile struct {
	Servers map[string]MCPServerConfig `json:"mcpServers"`
	Alt     map[string]MCPServerConfig `json:"mcp_servers"`
	Short   map[string]MCPServerConfig `json:"mcp"`
}

// LoadMCPConfig merges the profile mcp.json with the workspace's
// .mech/mcp.json (workspace entries win by name). Missing or invalid
// files are skipped, never fatal: a typo'd config must not stop the app.
func LoadMCPConfig(ws *Workspace) map[string]MCPServerConfig {
	out := map[string]MCPServerConfig{}
	merge := func(body []byte) {
		var f mcpConfigFile
		if err := json.Unmarshal(body, &f); err != nil {
			return
		}
		for _, m := range []map[string]MCPServerConfig{f.Servers, f.Alt, f.Short} {
			for name, cfg := range m {
				out[name] = cfg
			}
		}
	}
	if dir, ok := profileDir(); ok {
		if body, err := os.ReadFile(filepath.Join(dir, "mcp.json")); err == nil {
			merge(body)
		}
	}
	if ws != nil {
		if body, err := ws.ReadRaw(".mech/mcp.json"); err == nil {
			merge([]byte(body))
		}
	}
	return out
}

// MCPToolDef is one tool a server advertised, under its Mech name.
type MCPToolDef struct {
	Server      string
	Tool        string
	FullName    string
	Description string
	Schema      any
}

func mcpSanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "_"
	}
	return out
}

func mcpFullName(server, tool string) string {
	return "mcp__" + mcpSanitize(server) + "__" + mcpSanitize(tool)
}

// IsMCPToolName reports whether a model-requested tool came from a server.
func IsMCPToolName(name string) bool { return strings.HasPrefix(name, "mcp__") }

// ---------------------------------------------------------------------------
// Client (one server process, newline-delimited JSON-RPC over stdio)
// ---------------------------------------------------------------------------

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcMessage struct {
	ID     *int64          `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

type mcpStderrBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *mcpStderrBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len() > 8192 {
		b.buf.Reset()
	}
	return b.buf.Write(p)
}

func (b *mcpStderrBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.buf.String())
}

type mcpClient struct {
	name    string
	cfg     MCPServerConfig
	cmd     *exec.Cmd
	stdin   *os.File
	writeMu sync.Mutex
	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan rpcMessage
	stderr  *mcpStderrBuffer
	dead    chan struct{}
	// namePrefix namespaces this client's tools (mcp__ for MCP servers,
	// plugin__ for plugins); hooks lists advertised hook capabilities.
	namePrefix string
	hooks      []string
}

func (c *mcpClient) fullName(tool string) string {
	prefix := c.namePrefix
	if prefix == "" {
		prefix = "mcp__"
	}
	return prefix + mcpSanitize(c.name) + "__" + mcpSanitize(tool)
}

func (c *mcpClient) hasHook(hook string) bool {
	for _, h := range c.hooks {
		if h == hook {
			return true
		}
	}
	return false
}

func startMCPClient(name string, cfg MCPServerConfig) (*mcpClient, error) {
	cmd := exec.Command(cfg.Command, cfg.Args...)
	env := os.Environ()
	for k, v := range cfg.Env {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	hideConsole(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	c := &mcpClient{
		name: name, cfg: cfg, cmd: cmd,
		pending:    map[int64]chan rpcMessage{},
		stderr:     &mcpStderrBuffer{},
		dead:       make(chan struct{}),
		namePrefix: "mcp__",
	}
	if f, ok := stdin.(*os.File); ok {
		c.stdin = f
	}
	cmd.Stderr = c.stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go c.readLoop(stdout)
	go func() {
		_ = cmd.Wait()
		close(c.dead)
	}()
	return c, nil
}

func (c *mcpClient) readLoop(r interface{ Read([]byte) (int, error) }) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var msg rpcMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			continue
		}
		if msg.Method != "" {
			if msg.ID != nil {
				/* A server→client request (ping and friends): answer with an
				   empty result rather than leaving the server waiting. */
				c.write(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": map[string]any{}})
			}
			continue
		}
		if msg.ID == nil {
			continue
		}
		c.mu.Lock()
		ch, ok := c.pending[*msg.ID]
		if ok {
			delete(c.pending, *msg.ID)
		}
		c.mu.Unlock()
		if ok {
			ch <- msg
		}
	}
}

func (c *mcpClient) write(v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.stdin == nil {
		return fmt.Errorf("server stdin is closed")
	}
	_, err = c.stdin.Write(append(body, '\n'))
	return err
}

func (c *mcpClient) call(method string, params any, timeout time.Duration) (json.RawMessage, error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan rpcMessage, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	if err := c.write(req); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case msg := <-ch:
		if msg.Error != nil {
			return nil, fmt.Errorf("%s failed (%d): %s", method, msg.Error.Code, msg.Error.Message)
		}
		return msg.Result, nil
	case <-c.dead:
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		if tail := c.stderr.String(); tail != "" {
			return nil, fmt.Errorf("%s: server exited: %s", method, lastLine(tail))
		}
		return nil, fmt.Errorf("%s: server process exited", method)
	case <-timer.C:
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, fmt.Errorf("%s timed out after %s", method, timeout)
	}
}

func (c *mcpClient) notify(method string) {
	_ = c.write(map[string]any{"jsonrpc": "2.0", "method": method})
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}

func (c *mcpClient) timeout() time.Duration {
	if c.cfg.Timeout > 0 {
		return time.Duration(c.cfg.Timeout) * time.Second
	}
	return 120 * time.Second
}

func (c *mcpClient) stop() {
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
}

type mcpToolWire struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// handshake runs initialize + tools/list and returns the advertised tools.
// Capabilities advertised back (plugins declare hooks this way) land on
// the client for the plugin manager to consult.
func (c *mcpClient) handshake() ([]MCPToolDef, error) {
	initRaw, err := c.call("initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "mech", "version": "0.1.0"},
	}, 30*time.Second)
	if err != nil {
		return nil, err
	}
	var caps struct {
		Capabilities struct {
			Hooks []string `json:"hooks"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(initRaw, &caps); err == nil {
		c.hooks = caps.Capabilities.Hooks
	}
	c.notify("notifications/initialized")
	raw, err := c.call("tools/list", map[string]any{}, 30*time.Second)
	if err != nil {
		return nil, err
	}
	var listed struct {
		Tools []mcpToolWire `json:"tools"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		return nil, err
	}
	out := make([]MCPToolDef, 0, len(listed.Tools))
	for _, t := range listed.Tools {
		var schema any
		if len(t.InputSchema) > 0 {
			_ = json.Unmarshal(t.InputSchema, &schema)
		}
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, MCPToolDef{
			Server: c.name, Tool: t.Name, FullName: c.fullName(t.Name),
			Description: t.Description, Schema: schema,
		})
	}
	return out, nil
}

func (c *mcpClient) callTool(tool string, args map[string]any) (string, bool, error) {
	if args == nil {
		args = map[string]any{}
	}
	raw, err := c.call("tools/call", map[string]any{"name": tool, "arguments": args}, c.timeout())
	if err != nil {
		return "", false, err
	}
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError           bool            `json:"isError"`
		StructuredContent json.RawMessage `json:"structuredContent"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", false, err
	}
	var parts []string
	for _, ct := range res.Content {
		if ct.Text != "" {
			parts = append(parts, ct.Text)
		}
	}
	text := strings.Join(parts, "\n")
	if text == "" && len(res.StructuredContent) > 0 {
		text = string(res.StructuredContent)
	}
	if text == "" {
		text = "(no output)"
	}
	return truncateRunes(text, 12000), res.IsError, nil
}

// ---------------------------------------------------------------------------
// Manager (one per app process; servers start in the background)
// ---------------------------------------------------------------------------

type MCPManager struct {
	mu         sync.Mutex
	clients    map[string]*mcpClient
	defs       map[string]MCPToolDef
	status     map[string]string
	startedFor string
	running    bool
}

func NewMCPManager() *MCPManager {
	return &MCPManager{
		clients: map[string]*mcpClient{},
		defs:    map[string]MCPToolDef{},
		status:  map[string]string{},
	}
}

// defaultMCP is the app-process manager. One desktop app owns one set of
// servers; tests that need isolation build their own manager.
var defaultMCP = NewMCPManager()

func mcpRootKey(ws *Workspace) string {
	if ws == nil {
		return ""
	}
	return ws.Root()
}

// Start loads configuration for ws and spawns its servers in the
// background. Calling it again for the same workspace while running is a
// no-op; a different workspace restarts the set.
func (m *MCPManager) Start(ws *Workspace) {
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
	cfg := LoadMCPConfig(ws)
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
			m.setStatus(name, "remote (http/sse) servers are not supported yet")
		case serverCfg.Command == "":
			m.setStatus(name, "no command configured")
		default:
			m.setStatus(name, "starting…")
			go m.startOne(name, serverCfg)
		}
	}
}

// Reload stops everything and starts fresh from the config on disk.
func (m *MCPManager) Reload(ws *Workspace) {
	m.StopAll()
	m.mu.Lock()
	m.startedFor = "\x00reload"
	m.running = false
	m.mu.Unlock()
	m.Start(ws)
}

func (m *MCPManager) startOne(name string, cfg MCPServerConfig) {
	client, err := startMCPClient(name, cfg)
	if err != nil {
		m.setStatus(name, "failed to start: "+err.Error())
		return
	}
	m.mu.Lock()
	m.clients[name] = client
	m.mu.Unlock()

	defs, err := client.handshake()
	if err != nil {
		m.setStatus(name, "handshake failed: "+err.Error())
		return
	}
	m.mu.Lock()
	for _, d := range defs {
		m.defs[d.FullName] = d
	}
	m.status[name] = fmt.Sprintf("ready, %d tool(s)", len(defs))
	m.mu.Unlock()
}

func (m *MCPManager) setStatus(name, s string) {
	m.mu.Lock()
	m.status[name] = s
	m.mu.Unlock()
}

// StopAll kills every server process this manager started.
func (m *MCPManager) StopAll() {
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

// Tools snapshots the registered tool definitions, sorted by name.
func (m *MCPManager) Tools() []MCPToolDef {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]MCPToolDef, 0, len(m.defs))
	for _, d := range m.defs {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FullName < out[j].FullName })
	return out
}

// Names returns the full Mech names of every registered MCP tool.
func (m *MCPManager) Names() []string {
	tools := m.Tools()
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.FullName)
	}
	return names
}

// StatusLines renders one line per configured server for /mcp.
func (m *MCPManager) StatusLines() []string {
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

// toolsLocked is Tools without re-locking, for callers already holding mu.
func (m *MCPManager) toolsLocked() []MCPToolDef {
	out := make([]MCPToolDef, 0, len(m.defs))
	for _, d := range m.defs {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FullName < out[j].FullName })
	return out
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

// Call runs one MCP tool by its Mech full name.
func (m *MCPManager) Call(fullName string, args map[string]any) ToolOutcome {
	m.mu.Lock()
	def, ok := m.defs[fullName]
	client := m.clients[def.Server]
	m.mu.Unlock()
	if !ok || client == nil {
		return ToolOutcome{false, fullName + " is not available", "Error: MCP tool " + fullName + " is not running (see /mcp)"}
	}
	text, isErr, err := client.callTool(def.Tool, args)
	if err != nil {
		return ToolOutcome{false, fmt.Sprintf("mcp %s failed", def.Server), "Error: " + err.Error()}
	}
	if isErr {
		return ToolOutcome{false, fmt.Sprintf("mcp %s reported an error", def.Server), text}
	}
	return ToolOutcome{true, fmt.Sprintf("mcp %s: %s", def.Server, def.Tool), text}
}

// MCPNames is the process manager's tool names, for ModeTools.
func MCPNames() []string { return defaultMCP.Names() }

// mcpDefFor renders one registered tool in canonical OpenAI shape, for
// toolDefsFor. The protocol translators read name/description/parameters
// out of that shape, so one def serves every provider.
func mcpDefFor(name string) (any, bool) {
	m := defaultMCP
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
			"description": desc + " (MCP server " + def.Server + ")",
			"parameters":  def.Schema,
		},
	}, true
}
