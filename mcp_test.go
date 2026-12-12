package mech

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Config shapes from the wild: profile file with a string command,
// workspace file with an array command (OpenCode spelling), an alias key
// (mcp_servers), an environment alias, a disabled entry, and a workspace
// entry overriding a profile entry of the same name.
func TestMCPConfigShapes(t *testing.T) {
	useTempStore(t)
	dir, ok := profileDir()
	if !ok {
		t.Fatal("no profile dir")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mcp.json"), []byte(
		`{"mcpServers":{"global":{"command":"srv-global","args":["a"],"env":{"K":"V"}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	wsDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(wsDir, ".mech"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, ".mech", "mcp.json"), []byte(
		`{"mcp_servers":{"local":{"command":["srv-local","--flag"],"environment":{"X":"Y"}},"global":{"command":"srv-overridden"},"off":{"command":"never","disabled":true}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := NewWorkspace(wsDir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := LoadMCPConfig(ws)
	if got := cfg["global"].Command; got != "srv-overridden" {
		t.Fatalf("global command = %q, want workspace override srv-overridden", got)
	}
	if got := cfg["local"]; got.Command != "srv-local" || len(got.Args) != 1 || got.Args[0] != "--flag" || got.Env["X"] != "Y" {
		t.Fatalf("local config = %+v, want array command split with env alias", got)
	}
	if !cfg["off"].Disabled {
		t.Fatal("off server not marked disabled")
	}
}

// TestHelperProcessMCPServer is the fake MCP server: the client test
// re-executes this test binary with MECH_TEST_MCP_SERVER=1 and speaks real
// JSON-RPC over its stdio. Without the env it is an ordinary passing test.
func TestHelperProcessMCPServer(t *testing.T) {
	if os.Getenv("MECH_TEST_MCP_SERVER") != "1" {
		return
	}
	serveFakeMCP(os.Stdin, os.Stdout)
	os.Exit(0)
}

func serveFakeMCP(in io.Reader, out io.Writer) {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	enc := json.NewEncoder(out)
	for sc.Scan() {
		var msg struct {
			ID     *int64          `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil || msg.ID == nil {
			continue
		}
		reply := func(result any) {
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": result})
		}
		switch msg.Method {
		case "initialize":
			reply(map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "fake", "version": "0"},
			})
		case "tools/list":
			reply(map[string]any{"tools": []any{map[string]any{
				"name":        "echo",
				"description": "Echo the text back",
				"inputSchema": map[string]any{
					"type":       "object",
					"properties": map[string]any{"text": map[string]any{"type": "string"}},
					"required":   []any{"text"},
				},
			}}})
		case "tools/call":
			var p struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			text, _ := p.Arguments["text"].(string)
			reply(map[string]any{"content": []any{map[string]any{"type": "text", "text": "echo: " + text}}})
		default:
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": *msg.ID,
				"error": map[string]any{"code": -32601, "message": "method not found"}})
		}
	}
}

// The client spawns the server, handshakes, registers its tool under a
// sanitized Mech name, calls it, and the wire layer advertises it.
func TestMCPClientEcho(t *testing.T) {
	useTempStore(t)
	dir, ok := profileDir()
	if !ok {
		t.Fatal("no profile dir")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfgJSON := fmt.Sprintf(`{"mcpServers":{"fake":{"command":%q,"args":["-test.run=TestHelperProcessMCPServer"],"env":{"MECH_TEST_MCP_SERVER":"1"}}}}`, exe)
	if err := os.WriteFile(filepath.Join(dir, "mcp.json"), []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewMCPManager()
	defer mgr.StopAll()
	mgr.Start(ws)

	var tools []MCPToolDef
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		tools = mgr.Tools()
		if len(tools) == 1 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if len(tools) != 1 {
		t.Fatalf("registered tools = %v, status = %v", tools, mgr.StatusLines())
	}
	full := tools[0].FullName
	if full != "mcp__fake__echo" {
		t.Fatalf("full name = %q, want mcp__fake__echo", full)
	}
	out := mgr.Call(full, map[string]any{"text": "hello mcp"})
	if !out.Success || !strings.Contains(out.Detail, "echo: hello mcp") {
		t.Fatalf("call outcome = %+v", out)
	}

	/* The wire layer advertises registry tools by name, and Build mode
	   offers them — via the process manager the app actually uses. */
	defaultMCP.mu.Lock()
	defaultMCP.defs[full] = tools[0]
	defaultMCP.mu.Unlock()
	defer func() {
		defaultMCP.mu.Lock()
		delete(defaultMCP.defs, full)
		defaultMCP.mu.Unlock()
	}()
	defs := toolDefsFor([]string{full})
	if len(defs) != 1 || toolFn(defs[0])["name"] != full {
		t.Fatalf("toolDefsFor = %v, want one def named %s", defs, full)
	}
	found := false
	for _, n := range ModeBuild.ModeTools() {
		if n == full {
			found = true
		}
	}
	if !found {
		t.Fatal("Build mode does not offer the MCP tool")
	}
}
