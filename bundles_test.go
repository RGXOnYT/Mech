package mech

import (
	"strings"
	"testing"
)

// The shipped Roblox bundle carries the vendored upstream skills and the
// official Studio MCP server declaration.
func TestRobloxBundleContents(t *testing.T) {
	var b *Bundle
	for i, cand := range BuiltinBundles() {
		if cand.ID == "roblox-studio" {
			b = &BuiltinBundles()[i]
		}
	}
	if b == nil {
		t.Fatal("roblox-studio bundle missing")
	}
	if len(b.Skills) < 20 {
		t.Fatalf("bundle skills = %d, want the full upstream set (23)", len(b.Skills))
	}
	for _, sk := range b.Skills {
		if sk.Prompt == "" || strings.HasPrefix(sk.Prompt, "---") {
			t.Errorf("skill %q prompt empty or still carries frontmatter", sk.Name)
		}
	}
	cfg, ok := b.MCPServers["roblox"]
	if !ok || cfg.Command != "cmd.exe" || len(cfg.Args) != 2 || !strings.Contains(cfg.Args[1], "mcp.bat") {
		t.Fatalf("roblox MCP config = %+v", cfg)
	}
	if b.Note == "" {
		t.Error("bundle has no note (the Studio MCP enablement instructions)")
	}
}

// Installing the bundle lands skills in settings and the MCP server in
// the profile config, live; installing again skips what is present.
func TestApplyBundleInstalls(t *testing.T) {
	useTempStore(t)
	defer defaultMCP.StopAll()
	defer defaultPlugins.StopAll()

	ws, err := NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(NewFakeRuntime(), nil, "proj")
	a.workspace = ws

	summary, err := a.ApplyBundle("roblox-studio")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(summary, "23 skill(s) added") && !strings.Contains(summary, "skill(s) added") {
		t.Fatalf("summary = %q", summary)
	}
	loaded := LoadSettings()
	if _, ok := loaded.FindSkill("roblox-ui"); !ok {
		t.Fatal("roblox-ui skill not in settings after bundle install")
	}
	if _, ok := LoadMCPConfig(nil)["roblox"]; !ok {
		t.Fatal("roblox MCP server not in profile config after bundle install")
	}
	if !a.bundleInstalled(BuiltinBundles()[0]) {
		t.Fatal("bundle does not report installed after ApplyBundle")
	}

	summary, err = a.ApplyBundle("roblox-studio")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(summary, "0 skill(s) added") {
		t.Fatalf("second install summary = %q, want nothing re-added", summary)
	}
	if _, err := a.ApplyBundle("nope"); err == nil {
		t.Fatal("unknown bundle id applied without error")
	}
}
