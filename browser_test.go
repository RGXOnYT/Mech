package mech

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// End-to-end against a real headless Chromium: open, read, type, click,
// screenshot — the same calls the browser tool makes in production.
func TestBrowserToolFlow(t *testing.T) {
	if _, ok := findChromeBinary(); !ok {
		t.Skip("no Chrome/Chromium found on this machine")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head><title>Test Page</title></head><body>
			<h1>Hello Browser</h1>
			<input id="i">
			<button id="b" onclick="document.body.insertAdjacentHTML('beforeend','<p>clicked-now</p>')">Go</button>
			</body></html>`))
	}))
	defer srv.Close()

	ws, err := NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseBrowser()

	out, err := ws.BrowserAction("open", srv.URL, "", "", "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if !strings.Contains(out, "Test Page") {
		t.Fatalf("open detail = %q, want page title", out)
	}
	out, err = ws.BrowserAction("text", "", "", "", "")
	if err != nil || !strings.Contains(out, "Hello Browser") {
		t.Fatalf("text = %q, err=%v", out, err)
	}
	out, err = ws.BrowserAction("type", "", "#i", "typed-text", "")
	if err != nil || !strings.Contains(out, "typed-text") {
		t.Fatalf("type = %q, err=%v", out, err)
	}
	if _, err := ws.BrowserAction("click", "", "#b", "", ""); err != nil {
		t.Fatalf("click: %v", err)
	}
	out, err = ws.BrowserAction("text", "", "", "", "")
	if err != nil || !strings.Contains(out, "clicked-now") {
		t.Fatalf("text after click = %q, err=%v", out, err)
	}
	out, err = ws.BrowserAction("screenshot", "", "", "", "shot.png")
	if err != nil {
		t.Fatalf("screenshot: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws.Root(), "shot.png")); err != nil {
		t.Fatalf("screenshot file missing: %v (%s)", err, out)
	}
	if _, err := ws.BrowserAction("close", "", "", "", ""); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := ws.BrowserAction("text", "", "", "", ""); err == nil {
		t.Fatal("text after close succeeded, want no-browser error")
	}
}
