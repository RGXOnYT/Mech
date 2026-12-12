package mech

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Every preset, old and new, must be complete enough to connect: a base
// URL, a default model, and a real label. The new OpenAI-compatible rows
// live in extraPresets; this pins them all to the same contract.
func TestAllProvidersComplete(t *testing.T) {
	for _, p := range AllProviders {
		if p == Offline {
			continue
		}
		if p.BaseURL() == "" {
			t.Errorf("%s: no base URL", p.Label())
		}
		if p.DefaultModel() == "" {
			t.Errorf("%s: no default model", p.Label())
		}
		if got := p.Label(); got == "" || got == string(p) {
			t.Errorf("%s: label = %q, want a human name", p, got)
		}
		if len(p.BuiltinModels()) == 0 {
			t.Errorf("%s: no builtin models (picker would be empty before first fetch)", p.Label())
		}
	}
	if p, ok := ParseProvider("z.ai"); !ok || p != ZAI {
		t.Errorf("ParseProvider(z.ai) = %q,%v, want zai", p, ok)
	}
	if p, ok := ParseProvider("Kimi"); !ok || p != Moonshot {
		t.Errorf("ParseProvider(Kimi) = %q,%v, want moonshot", p, ok)
	}
	if !DeepSeek.NeedsKey() || LMStudio.NeedsKey() || Ollama.NeedsKey() {
		t.Error("key requirements wrong: deepseek needs one, lmstudio/ollama are keyless")
	}
}

// A multi-file patch applies edit + create + delete in one call, and a
// patch with one bad hunk applies nothing at all.
func TestApplyPatch(t *testing.T) {
	ws, err := NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ws.WriteFile("a.txt", "one\ntwo\nthree\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.WriteFile("c.txt", "gone\naway\n"); err != nil {
		t.Fatal(err)
	}
	diff := "--- a/a.txt\n" +
		"+++ b/a.txt\n" +
		"@@ -1,3 +1,3 @@\n" +
		" one\n" +
		"-two\n" +
		"+TWO\n" +
		" three\n" +
		"--- /dev/null\n" +
		"+++ b/b.txt\n" +
		"@@ -0,0 +1,2 @@\n" +
		"+hello\n" +
		"+b.txt\n" +
		"--- a/c.txt\n" +
		"+++ /dev/null\n" +
		"@@ -1,2 +0,0 @@\n" +
		"-gone\n" +
		"-away\n"
	out, err := ws.ApplyPatch(diff)
	if err != nil {
		t.Fatalf("ApplyPatch: %v", err)
	}
	if !strings.Contains(out, "patched a.txt") || !strings.Contains(out, "deleted") {
		t.Fatalf("summary = %q", out)
	}
	if got, _ := ws.ReadRaw("a.txt"); got != "one\nTWO\nthree\n" {
		t.Fatalf("a.txt = %q", got)
	}
	if got, _ := ws.ReadRaw("b.txt"); got != "hello\nb.txt\n" {
		t.Fatalf("b.txt = %q", got)
	}
	if _, err := ws.ReadRaw("c.txt"); err == nil {
		t.Fatal("c.txt still exists after deletion patch")
	}

	bad := "--- a/a.txt\n" +
		"+++ b/a.txt\n" +
		"@@ -1,3 +1,3 @@\n" +
		" one\n" +
		"-TWO\n" +
		"+dos\n" +
		" three\n" +
		"--- a/b.txt\n" +
		"+++ b/b.txt\n" +
		"@@ -1,2 +1,2 @@\n" +
		" WRONG-CONTEXT\n" +
		"-b.txt\n" +
		"+B\n"
	if _, err := ws.ApplyPatch(bad); err == nil {
		t.Fatal("bad patch applied without error")
	}
	if got, _ := ws.ReadRaw("a.txt"); got != "one\nTWO\nthree\n" {
		t.Fatalf("a.txt changed by a rejected patch: %q", got)
	}
}

// gofmt is the local always-available formatter; an unknown extension is
// a named error, not a silent no-op.
func TestFormatFile(t *testing.T) {
	ws, err := NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ws.WriteFile("x.go", "package p\n\nfunc  F( ) int {\nreturn 1\n}\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.FormatFile("x.go"); err != nil {
		t.Fatalf("FormatFile: %v", err)
	}
	got, _ := ws.ReadRaw("x.go")
	if !strings.Contains(got, "func F() int {") {
		t.Fatalf("x.go after format:\n%s", got)
	}
	if _, err := ws.WriteFile("y.xyz", "hi\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.FormatFile("y.xyz"); err == nil || !strings.Contains(err.Error(), "no formatter") {
		t.Fatalf("unknown ext err = %v, want no-formatter error", err)
	}
}

// A background process starts, polls as running, dies on kill, and polls
// as exited afterwards.
func TestProcessTool(t *testing.T) {
	ws, err := NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	out := ExecuteTool(ws, ToolCall{Name: "process", Arguments: map[string]any{
		"action": "start", "command": "Start-Sleep -Seconds 30",
	}})
	if !out.Success {
		t.Fatalf("process start failed: %+v", out)
	}
	fields := strings.Fields(out.Detail)
	if len(fields) < 2 || !strings.HasPrefix(fields[1], "p") {
		t.Fatalf("start detail = %q, want an id like p1", out.Detail)
	}
	id := strings.TrimSuffix(fields[1], ":")

	out = ExecuteTool(ws, ToolCall{Name: "process", Arguments: map[string]any{"action": "poll", "id": id}})
	if !out.Success || !strings.Contains(out.Detail, "running") {
		t.Fatalf("poll = %+v, want running", out)
	}
	out = ExecuteTool(ws, ToolCall{Name: "process", Arguments: map[string]any{"action": "kill", "id": id}})
	if !out.Success || !strings.Contains(out.Detail, "killed") {
		t.Fatalf("kill = %+v", out)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		out = ExecuteTool(ws, ToolCall{Name: "process", Arguments: map[string]any{"action": "poll", "id": id}})
		if strings.Contains(out.Detail, "exited") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("process never reported exited: %+v", out)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// http_request sends method/headers/body verbatim and reports status,
// headers and body — including non-2xx, which is the point of the tool.
func TestHTTPRequest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Test-Out", "present")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("got:" + string(body) + ":" + r.Header.Get("X-Test-In")))
	}))
	defer srv.Close()

	out, err := HTTPRequest("POST", srv.URL+"/x", map[string]string{"X-Test-In": "yes"}, "payload")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"HTTP 201", "X-Test-Out: present", "got:payload:yes"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	if _, err := HTTPRequest("TELEPORT", srv.URL, nil, ""); err == nil {
		t.Fatal("bogus method accepted")
	}
}
