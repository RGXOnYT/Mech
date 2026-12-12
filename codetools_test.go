package mech

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExecuteCodePython(t *testing.T) {
	ws, err := NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	out, err := ws.RunCodeSnippet("python", "print(1+1)", 0)
	if err != nil {
		t.Fatalf("python snippet: %v (out=%q)", err, out)
	}
	if !strings.Contains(out, "2") {
		t.Fatalf("out = %q, want 2", out)
	}
	out, err = ws.RunCodeSnippet("python", "raise SystemExit('boom')", 0)
	if err == nil {
		t.Fatalf("failing code succeeded, out=%q", out)
	}
}

func TestSendMessageDiscordAndTelegram(t *testing.T) {
	var gotPath, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	if _, err := SendMessage("discord", srv.URL+"/webhook", "hello there"); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/webhook" || !strings.Contains(gotBody, "hello there") {
		t.Fatalf("discord got path=%q body=%q", gotPath, gotBody)
	}

	oldBase := telegramAPIBase
	telegramAPIBase = srv.URL
	defer func() { telegramAPIBase = oldBase }()
	t.Setenv("TELEGRAM_BOT_TOKEN", "tok123")
	if _, err := SendMessage("telegram", "4242", "hi tg"); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/bottok123/sendMessage" || !strings.Contains(gotBody, "4242") {
		t.Fatalf("telegram got path=%q body=%q", gotPath, gotBody)
	}
	if _, err := SendMessage("telegram", "4242", ""); err == nil {
		t.Fatal("empty telegram text accepted")
	}
}
