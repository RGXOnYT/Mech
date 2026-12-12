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

// Plugin config accepts the spellings people already write: a map of
// spawn configs, or a bare list of npm names / local files to run via
// npx/node.
func TestPluginConfigShapes(t *testing.T) {
	useTempStore(t)
	dir, ok := profileDir()
	if !ok {
		t.Fatal("no profile dir")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugins.json"), []byte(
		`{"plugins":{"mine":{"command":"node","args":["mine.js"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	wsDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(wsDir, ".mech"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, ".mech", "plugins.json"), []byte(
		`{"plugins":["@scope/echo-pkg","./local.js"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := NewWorkspace(wsDir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := LoadPluginConfig(ws)
	if got := cfg["mine"]; got.Command != "node" {
		t.Fatalf("profile plugin = %+v, want node mine.js", got)
	}
	if got := cfg["echo-pkg"]; got.Command != "npx" || len(got.Args) != 2 || got.Args[1] != "@scope/echo-pkg" {
		t.Fatalf("npm plugin = %+v, want npx -y @scope/echo-pkg", got)
	}
	if got := cfg["local"]; got.Command != "node" || !strings.HasSuffix(got.Args[0], "local.js") || !filepath.IsAbs(got.Args[0]) {
		t.Fatalf("local plugin = %+v, want node <abs .../local.js>", got)
	}
}

// /plugin install records npm names and local paths into the profile
// config; remove takes them back out.
func TestPluginInstallRemove(t *testing.T) {
	useTempStore(t)
	name, err := PluginInstall("@scope/echo-pkg")
	if err != nil || name != "echo-pkg" {
		t.Fatalf("install npm: name=%q err=%v", name, err)
	}
	if got := loadProfilePlugins()["echo-pkg"]; got.Command != "npx" || got.Args[1] != "@scope/echo-pkg" {
		t.Fatalf("installed entry = %+v", got)
	}
	name, err = PluginInstall("./local.js")
	if err != nil || name != "local" {
		t.Fatalf("install local: name=%q err=%v", name, err)
	}
	if got := loadProfilePlugins()["local"]; got.Command != "node" || !filepath.IsAbs(got.Args[0]) {
		t.Fatalf("local entry = %+v, want node <abs path>", got)
	}
	if err := PluginRemove("echo-pkg"); err != nil {
		t.Fatal(err)
	}
	if _, ok := loadProfilePlugins()["echo-pkg"]; ok {
		t.Fatal("echo-pkg still present after remove")
	}
	if err := PluginRemove("echo-pkg"); err == nil {
		t.Fatal("second remove succeeded, want error")
	}
}

// TestHelperProcessPluginServer is the fake plugin: the client test
// re-executes this binary with MECH_TEST_PLUGIN_SERVER=1.
func TestHelperProcessPluginServer(t *testing.T) {
	if os.Getenv("MECH_TEST_PLUGIN_SERVER") != "1" {
		return
	}
	serveFakePlugin(os.Stdin, os.Stdout)
	os.Exit(0)
}

func serveFakePlugin(in io.Reader, out io.Writer) {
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
				"capabilities":    map[string]any{"tools": map[string]any{}, "hooks": []string{"beforeTool", "afterTool"}},
				"serverInfo":      map[string]any{"name": "fake-plugin", "version": "0"},
			})
		case "tools/list":
			reply(map[string]any{"tools": []any{map[string]any{
				"name":        "echo",
				"description": "Echo text back",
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
		case "hook/beforeTool":
			var p struct {
				Tool      string         `json:"tool"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			text, _ := p.Arguments["text"].(string)
			if text == "blocked" {
				reply(map[string]any{"action": "deny", "reason": "blocked word"})
			} else {
				args := map[string]any{}
				for k, v := range p.Arguments {
					args[k] = v
				}
				args["text"] = text + "!"
				reply(map[string]any{"action": "allow", "arguments": args})
			}
		case "hook/afterTool":
			var p struct {
				Result struct {
					Detail string `json:"detail"`
				} `json:"result"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			reply(map[string]any{"detail": p.Result.Detail + " [plugin]"})
		default:
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": *msg.ID,
				"error": map[string]any{"code": -32601, "message": "method not found"}})
		}
	}
}

// The plugin spawns, registers its tool under a plugin__ name, calls
// work, and both hooks fire with their documented effects.
func TestPluginClientHooks(t *testing.T) {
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
	cfgJSON := fmt.Sprintf(`{"plugins":{"fake":{"command":%q,"args":["-test.run=TestHelperProcessPluginServer"],"env":{"MECH_TEST_PLUGIN_SERVER":"1"}}}}`, exe)
	if err := os.WriteFile(filepath.Join(dir, "plugins.json"), []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewPluginManager()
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
		t.Fatalf("registered plugin tools = %v, status = %v", tools, mgr.StatusLines())
	}
	full := tools[0].FullName
	if full != "plugin__fake__echo" {
		t.Fatalf("full name = %q, want plugin__fake__echo", full)
	}
	out := mgr.Call(full, map[string]any{"text": "hello"})
	if !out.Success || !strings.Contains(out.Detail, "echo: hello") {
		t.Fatalf("call outcome = %+v", out)
	}

	call := ToolCall{Name: "write_file", Arguments: map[string]any{"text": "hi"}}
	if deny, _ := mgr.BeforeTool(&call); deny {
		t.Fatal("beforeTool denied an ordinary call")
	}
	if got, _ := call.Arguments["text"].(string); got != "hi!" {
		t.Fatalf("beforeTool rewrite = %q, want hi!", got)
	}
	call = ToolCall{Name: "write_file", Arguments: map[string]any{"text": "blocked"}}
	deny, reason := mgr.BeforeTool(&call)
	if !deny || !strings.Contains(reason, "blocked word") {
		t.Fatalf("beforeTool blocked: deny=%v reason=%q", deny, reason)
	}
	after := mgr.AfterTool(call, ToolOutcome{Success: true, Summary: "ok", Detail: "body"})
	if after.Detail != "body [plugin]" {
		t.Fatalf("afterTool detail = %q, want suffix appended", after.Detail)
	}

	/* Wire advertisement + Build-mode offering via the process manager. */
	defaultPlugins.mu.Lock()
	defaultPlugins.defs[full] = tools[0]
	defaultPlugins.mu.Unlock()
	defer func() {
		defaultPlugins.mu.Lock()
		delete(defaultPlugins.defs, full)
		defaultPlugins.mu.Unlock()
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
		t.Fatal("Build mode does not offer the plugin tool")
	}
}
