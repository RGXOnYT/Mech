package mech

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Browser automation over the Chrome DevTools Protocol — the Hermes
// browser_* shape in one tool: open a page in a headless Chromium the
// workspace owns, read its text, click, type, screenshot, close. The
// browser is a child process per workspace, killed on close/shutdown.

type browserSession struct {
	cmd     *exec.Cmd
	conn    *websocket.Conn
	mu      sync.Mutex
	nextID  int
	pending map[int]chan browserRPCResult
	sessID  string
	userDir string
}

type browserRPCResult struct {
	result json.RawMessage
	err    error
}

func findChromeBinary() (string, bool) {
	if p := strings.TrimSpace(os.Getenv("CHROME_PATH")); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p, true
		}
	}
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			dirs, _ := filepath.Glob(filepath.Join(la, "ms-playwright", "chromium-*", "chrome-win64", "chrome.exe"))
			sort.Sort(sort.Reverse(sort.StringSlice(dirs)))
			candidates = append(candidates, dirs...)
		}
		candidates = append(candidates,
			`C:\Program Files\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
			`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
		)
	case "darwin":
		candidates = append(candidates,
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge")
	default:
		candidates = append(candidates, "/usr/bin/google-chrome", "/usr/bin/chromium", "/usr/bin/chromium-browser")
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c, true
		}
	}
	if p, err := exec.LookPath("chrome"); err == nil {
		return p, true
	}
	return "", false
}

func (w *Workspace) BrowserAction(action, url, selector, text, path string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "open":
		return w.browserOpen(url)
	case "text":
		code := `(() => document.body ? document.body.innerText : '')()`
		v, err := w.browserEval(code)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(v) == "" {
			v = "(no visible text)"
		}
		return truncateRunes(v, 12000), nil
	case "click":
		if strings.TrimSpace(selector) == "" {
			return "", fmt.Errorf("browser click needs a selector")
		}
		selJSON, _ := json.Marshal(selector)
		code := fmt.Sprintf(`(() => { const el = document.querySelector(%s); if (!el) return 'NOTFOUND'; el.scrollIntoView(); el.click(); return 'clicked'; })()`, selJSON)
		v, err := w.browserEval(code)
		if err != nil {
			return "", err
		}
		if v == "NOTFOUND" {
			return "", fmt.Errorf("no element matches selector %q", selector)
		}
		return "clicked " + selector, nil
	case "type":
		if strings.TrimSpace(selector) == "" {
			return "", fmt.Errorf("browser type needs a selector")
		}
		selJSON, _ := json.Marshal(selector)
		textJSON, _ := json.Marshal(text)
		code := fmt.Sprintf(`(() => { const el = document.querySelector(%s); if (!el) return 'NOTFOUND'; el.focus(); el.value = %s; el.dispatchEvent(new Event('input', {bubbles:true})); el.dispatchEvent(new Event('change', {bubbles:true})); return el.value; })()`, selJSON, textJSON)
		v, err := w.browserEval(code)
		if err != nil {
			return "", err
		}
		if v == "NOTFOUND" {
			return "", fmt.Errorf("no element matches selector %q", selector)
		}
		return fmt.Sprintf("typed into %s: %s", selector, v), nil
	case "screenshot":
		return w.browserScreenshot(path)
	case "close":
		w.CloseBrowser()
		return "browser closed", nil
	default:
		return "", fmt.Errorf("unknown browser action %q (open, text, click, type, screenshot, close)", action)
	}
}

func (w *Workspace) browserOpen(url string) (string, error) {
	if err := w.ensureBrowser(); err != nil {
		return "", err
	}
	if strings.TrimSpace(url) == "" {
		url = "about:blank"
	}
	b := w.browser
	if _, err := b.call("Page.navigate", map[string]any{"url": url}); err != nil {
		return "", err
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		v, err := w.browserEval(`document.readyState`)
		if err == nil && v == "complete" {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	title, _ := w.browserEval(`document.title`)
	return fmt.Sprintf("opened %s — title: %s", url, title), nil
}

func (w *Workspace) browserScreenshot(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		path = "browser-screenshot.png"
	}
	b := w.browser
	if b == nil {
		return "", fmt.Errorf("no browser open — use action open first")
	}
	raw, err := b.call("Page.captureScreenshot", map[string]any{"format": "png"})
	if err != nil {
		return "", err
	}
	var res struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", err
	}
	data, err := base64.StdEncoding.DecodeString(res.Data)
	if err != nil {
		return "", err
	}
	_ = CaptureSnapshot(w, "browser", []string{path})
	full, err := w.Resolve(path)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(full, data, 0o644); err != nil {
		return "", err
	}
	return fmt.Sprintf("screenshot saved to %s (%d bytes)", path, len(data)), nil
}

func (w *Workspace) browserEval(code string) (string, error) {
	w.browserMu.Lock()
	b := w.browser
	w.browserMu.Unlock()
	if b == nil {
		return "", fmt.Errorf("no browser open — use action open first")
	}
	raw, err := b.call("Runtime.evaluate", map[string]any{"expression": code, "returnByValue": true})
	if err != nil {
		return "", err
	}
	var r struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return "", err
	}
	if r.ExceptionDetails != nil {
		return "", fmt.Errorf("page evaluation failed: %s", r.ExceptionDetails.Text)
	}
	if len(r.Result.Value) == 0 {
		return "", nil
	}
	var s string
	if err := json.Unmarshal(r.Result.Value, &s); err == nil {
		return s, nil
	}
	return string(r.Result.Value), nil
}

func (w *Workspace) ensureBrowser() error {
	w.browserMu.Lock()
	defer w.browserMu.Unlock()
	if w.browser != nil {
		return nil
	}
	chrome, ok := findChromeBinary()
	if !ok {
		return fmt.Errorf("no Chrome/Chromium found (set CHROME_PATH, or install Chrome)")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	userDir, err := os.MkdirTemp("", "mech-browser-*")
	if err != nil {
		return err
	}
	cmd := exec.Command(chrome,
		"--headless=new", "--disable-gpu", "--hide-scrollbars", "--no-first-run",
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--user-data-dir="+userDir, "about:blank")
	hideConsole(cmd)
	if err := cmd.Start(); err != nil {
		os.RemoveAll(userDir)
		return err
	}
	b := &browserSession{cmd: cmd, pending: map[int]chan browserRPCResult{}, userDir: userDir}

	// Wait for the DevTools HTTP endpoint, then attach to its target.
	var wsURL string
	deadline := time.Now().Add(30 * time.Second)
	client := &http.Client{Timeout: 2 * time.Second}
	for time.Now().Before(deadline) {
		resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/json/version", port))
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			var v struct {
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			if json.Unmarshal(body, &v) == nil && v.WebSocketDebuggerURL != "" {
				wsURL = v.WebSocketDebuggerURL
				break
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	if wsURL == "" {
		_ = cmd.Process.Kill()
		os.RemoveAll(userDir)
		return fmt.Errorf("Chrome did not open its DevTools port")
	}
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		_ = cmd.Process.Kill()
		os.RemoveAll(userDir)
		return err
	}
	b.conn = conn
	go b.readLoop()
	// Create a target and attach flattened (the verify.js pattern).
	tRaw, err := b.callRaw("Target.createTarget", map[string]any{"url": "about:blank"}, "")
	if err != nil {
		b.killLocked()
		return err
	}
	var tRes struct {
		TargetID string `json:"targetId"`
	}
	if err := json.Unmarshal(tRaw, &tRes); err != nil {
		b.killLocked()
		return err
	}
	aRaw, err := b.callRaw("Target.attachToTarget", map[string]any{"targetId": tRes.TargetID, "flatten": true}, "")
	if err != nil {
		b.killLocked()
		return err
	}
	var aRes struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(aRaw, &aRes); err != nil {
		b.killLocked()
		return err
	}
	b.sessID = aRes.SessionID
	if _, err := b.call("Page.enable", map[string]any{}); err != nil {
		b.killLocked()
		return err
	}
	w.browser = b
	return nil
}

func (b *browserSession) killLocked() {
	if b.conn != nil {
		_ = b.conn.Close()
	}
	if b.cmd != nil && b.cmd.Process != nil {
		_ = b.cmd.Process.Kill()
	}
	os.RemoveAll(b.userDir)
}

// CloseBrowser tears down the workspace browser, if any.
func (w *Workspace) CloseBrowser() {
	w.browserMu.Lock()
	b := w.browser
	w.browser = nil
	w.browserMu.Unlock()
	if b != nil {
		b.killLocked()
	}
}

func (b *browserSession) readLoop() {
	for {
		_, data, err := b.conn.ReadMessage()
		if err != nil {
			b.mu.Lock()
			for id, ch := range b.pending {
				ch <- browserRPCResult{err: fmt.Errorf("browser connection closed")}
				delete(b.pending, id)
			}
			b.mu.Unlock()
			return
		}
		var msg struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(data, &msg); err != nil || msg.ID == 0 {
			continue
		}
		b.mu.Lock()
		ch, ok := b.pending[msg.ID]
		if ok {
			delete(b.pending, msg.ID)
		}
		b.mu.Unlock()
		if ok {
			if msg.Error != nil {
				ch <- browserRPCResult{err: fmt.Errorf("%s", msg.Error.Message)}
			} else {
				ch <- browserRPCResult{result: msg.Result}
			}
		}
	}
}

// callRaw sends one CDP command; sessionID "" means browser-level.
func (b *browserSession) callRaw(method string, params any, sessionID string) (json.RawMessage, error) {
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	ch := make(chan browserRPCResult, 1)
	b.pending[id] = ch
	b.mu.Unlock()

	req := map[string]any{"id": id, "method": method, "params": params}
	if sessionID != "" {
		req["sessionId"] = sessionID
	}
	body, _ := json.Marshal(req)
	b.mu.Lock()
	err := b.conn.WriteMessage(websocket.TextMessage, body)
	b.mu.Unlock()
	if err != nil {
		b.mu.Lock()
		delete(b.pending, id)
		b.mu.Unlock()
		return nil, err
	}
	timer := time.NewTimer(60 * time.Second)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.result, r.err
	case <-timer.C:
		b.mu.Lock()
		delete(b.pending, id)
		b.mu.Unlock()
		return nil, fmt.Errorf("%s timed out", method)
	}
}

// call sends a command on the attached page session.
func (b *browserSession) call(method string, params any) (json.RawMessage, error) {
	return b.callRaw(method, params, b.sessID)
}
