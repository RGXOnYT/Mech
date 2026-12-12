package mech

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LSP support via gopls (the OpenCode lsp tool's shape, Go-first):
// diagnostics from publishDiagnostics, definition/references/hover/
// symbols over stdio JSON-RPC with Content-Length framing. One gopls
// process per workspace, documents tracked by URI + version. When gopls
// is unavailable, diagnostics falls back to the compiler-based checks in
// diagnostics.go; the other actions say so plainly.

type lspClient struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	writeMu sync.Mutex
	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan lspResult
	docs    map[string]int
	diagsMu sync.Mutex
	diags   map[string][]lspDiagnostic
	seen    map[string]bool
	pubSeq  map[string]int
	dead    chan struct{}
}

type lspResult struct {
	result json.RawMessage
	err    error
}

type lspPos struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type lspRange struct {
	Start lspPos `json:"start"`
	End   lspPos `json:"end"`
}

type lspDiagnostic struct {
	Range    lspRange `json:"range"`
	Severity int      `json:"severity"`
	Message  string   `json:"message"`
	Source   string   `json:"source"`
}

type lspLocation struct {
	URI   string   `json:"uri"`
	Range lspRange `json:"range"`
}

func fileURI(abs string) string {
	u := url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(abs)}
	return u.String()
}

func (w *Workspace) ensureLSP() (*lspClient, error) {
	w.lspMu.Lock()
	defer w.lspMu.Unlock()
	if w.lsp != nil {
		return w.lsp, nil
	}
	bin, err := exec.LookPath("gopls")
	if err != nil {
		return nil, fmt.Errorf("gopls not installed (go install golang.org/x/tools/gopls@latest)")
	}
	cmd := exec.Command(bin, "serve")
	cmd.Dir = w.root
	hideConsole(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	c := &lspClient{
		cmd: cmd, stdin: stdin,
		pending: map[int64]chan lspResult{},
		docs:    map[string]int{},
		diags:   map[string][]lspDiagnostic{},
		seen:    map[string]bool{},
		pubSeq:  map[string]int{},
		dead:    make(chan struct{}),
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go c.readLoop(stdout)
	go func() {
		_ = cmd.Wait()
		close(c.dead)
	}()
	if _, err := c.call("initialize", map[string]any{
		"processId": os.Getpid(),
		"rootUri":   fileURI(w.root),
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				"publishDiagnostics": map[string]any{},
				"hover":              map[string]any{"contentFormat": []string{"markdown", "plaintext"}},
				"definition":         map[string]any{},
				"references":         map[string]any{},
				"documentSymbol":     map[string]any{},
			},
		},
	}, 30*time.Second); err != nil {
		c.kill()
		return nil, fmt.Errorf("gopls initialize: %w", err)
	}
	c.notify("initialized", map[string]any{})
	w.lsp = c
	return c, nil
}

// CloseLSP stops the workspace's gopls, if any.
func (w *Workspace) CloseLSP() {
	w.lspMu.Lock()
	c := w.lsp
	w.lsp = nil
	w.lspMu.Unlock()
	if c != nil {
		c.kill()
	}
}

func (c *lspClient) kill() {
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
}

func (c *lspClient) readLoop(r io.Reader) {
	br := bufio.NewReader(r)
	for {
		length := -1
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimSpace(line)
			if line == "" {
				break
			}
			if strings.HasPrefix(strings.ToLower(line), "content-length:") {
				n, err := strconv.Atoi(strings.TrimSpace(line[len("content-length:"):]))
				if err == nil {
					length = n
				}
			}
		}
		if length < 0 {
			return
		}
		body := make([]byte, length)
		if _, err := io.ReadFull(br, body); err != nil {
			return
		}
		c.dispatch(body)
	}
}

func (c *lspClient) dispatch(body []byte) {
	var msg struct {
		ID     *int64          `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &msg); err != nil {
		return
	}
	if msg.Method == "textDocument/publishDiagnostics" {
		var p struct {
			URI         string          `json:"uri"`
			Diagnostics []lspDiagnostic `json:"diagnostics"`
		}
		if err := json.Unmarshal(msg.Params, &p); err == nil {
			c.diagsMu.Lock()
			c.diags[p.URI] = p.Diagnostics
			c.seen[p.URI] = true
			c.pubSeq[p.URI]++
			c.diagsMu.Unlock()
		}
		return
	}
	if msg.Method != "" {
		if msg.ID != nil {
			c.write(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": nil})
		}
		return
	}
	if msg.ID == nil {
		return
	}
	c.mu.Lock()
	ch, ok := c.pending[*msg.ID]
	if ok {
		delete(c.pending, *msg.ID)
	}
	c.mu.Unlock()
	if !ok {
		return
	}
	if msg.Error != nil {
		ch <- lspResult{err: fmt.Errorf("%s", msg.Error.Message)}
	} else {
		ch <- lspResult{result: msg.Result}
	}
}

func (c *lspClient) write(v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := fmt.Fprintf(c.stdin, "Content-Length: %d\r\n\r\n", len(body)); err != nil {
		return err
	}
	_, err = c.stdin.Write(body)
	return err
}

func (c *lspClient) notify(method string, params any) {
	_ = c.write(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (c *lspClient) call(method string, params any, timeout time.Duration) (json.RawMessage, error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan lspResult, 1)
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
	case r := <-ch:
		return r.result, r.err
	case <-c.dead:
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, fmt.Errorf("gopls exited during %s", method)
	case <-timer.C:
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, fmt.Errorf("%s timed out after %s", method, timeout)
	}
}

// open registers (or refreshes) a document with gopls.
func (c *lspClient) open(uri, text string) {
	c.mu.Lock()
	ver, exists := c.docs[uri]
	if exists {
		ver++
		c.docs[uri] = ver
	}
	c.mu.Unlock()
	if exists {
		c.notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": ver},
			"contentChanges": []any{map[string]any{"text": text}},
		})
		return
	}
	c.mu.Lock()
	c.docs[uri] = 1
	c.mu.Unlock()
	c.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{"uri": uri, "languageId": "go", "version": 1, "text": text},
	})
}

func (c *lspClient) diagnosticsFor(uri string) ([]lspDiagnostic, bool, int) {
	c.diagsMu.Lock()
	defer c.diagsMu.Unlock()
	ds, ok := c.diags[uri]
	return ds, c.seen[uri] && ok, c.pubSeq[uri]
}

func (c *lspClient) publishSeq(uri string) int {
	c.diagsMu.Lock()
	defer c.diagsMu.Unlock()
	return c.pubSeq[uri]
}

func uriToRel(w *Workspace, uri string) string {
	u, err := url.Parse(uri)
	if err != nil {
		return uri
	}
	p := u.Path
	if len(p) > 1 && p[0] == '/' && len(p) > 2 && p[2] == ':' {
		p = p[1:]
	}
	if rel, err := filepath.Rel(w.root, filepath.FromSlash(p)); err == nil {
		return filepath.ToSlash(rel)
	}
	return p
}

func formatLocations(w *Workspace, raw json.RawMessage, capN int) string {
	var locs []lspLocation
	if err := json.Unmarshal(raw, &locs); err != nil {
		var one lspLocation
		if err := json.Unmarshal(raw, &one); err != nil || one.URI == "" {
			return "(no locations)"
		}
		locs = []lspLocation{one}
	}
	if len(locs) == 0 {
		return "(no locations)"
	}
	var lines []string
	for i, l := range locs {
		if i >= capN {
			lines = append(lines, fmt.Sprintf("… and %d more", len(locs)-capN))
			break
		}
		lines = append(lines, fmt.Sprintf("%s:%d:%d", uriToRel(w, l.URI), l.Range.Start.Line+1, l.Range.Start.Character+1))
	}
	return strings.Join(lines, "\n")
}

type lspSymbol struct {
	Name     string      `json:"name"`
	Kind     int         `json:"kind"`
	Range    lspRange    `json:"range"`
	Children []lspSymbol `json:"children,omitempty"`
}

func flattenSymbols(syms []lspSymbol, depth int, out *[]string) {
	for _, s := range syms {
		*out = append(*out, fmt.Sprintf("%s%s (%s) at line %d", strings.Repeat("  ", depth), s.Name, symbolKindName(s.Kind), s.Range.Start.Line+1))
		if len(*out) >= 100 {
			return
		}
		flattenSymbols(s.Children, depth+1, out)
	}
}

func symbolKindName(k int) string {
	switch k {
	case 5:
		return "class"
	case 6:
		return "method"
	case 11:
		return "interface"
	case 12:
		return "function"
	case 13:
		return "variable"
	case 14:
		return "constant"
	default:
		return "symbol"
	}
}

var lspSeverityNames = map[int]string{1: "error", 2: "warning", 3: "info", 4: "hint"}

// LSPAction runs one lsp-tool action. Positions are 1-based, matching the
// line numbers read_file prints.
func (w *Workspace) LSPAction(action, path string, line, col int) (string, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("lsp needs a path")
	}
	full, err := w.Resolve(path)
	if err != nil {
		return "", err
	}
	text, err := w.ReadRaw(path)
	if err != nil {
		return "", err
	}
	rel := path

	client, lerr := w.ensureLSP()
	if lerr != nil {
		if action == "diagnostics" {
			out, derr := w.Diagnostics(path)
			if derr != nil {
				return "", derr
			}
			return out + "\n\n(gopls unavailable: " + lerr.Error() + "; compiler checks used instead)", nil
		}
		return "", lerr
	}
	uri := fileURI(full)
	seqBefore := client.publishSeq(uri)
	client.open(uri, text)
	pos := map[string]any{"line": max0(line - 1), "character": max0(col - 1)}
	td := map[string]any{"uri": uri}

	switch action {
	case "diagnostics":
		/* Wait for a publish NEWER than the one before this open/change:
		   a previously published clean result must not answer for edited
		   text that gopls has not re-analyzed yet. */
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			if _, _, seq := client.diagnosticsFor(uri); seq > seqBefore {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		ds, published, _ := client.diagnosticsFor(uri)
		if !published {
			return fmt.Sprintf("no diagnostics published for %s yet (gopls may still be analyzing)", rel), nil
		}
		if len(ds) == 0 {
			return fmt.Sprintf("no diagnostics for %s", rel), nil
		}
		sort.Slice(ds, func(i, j int) bool {
			if ds[i].Range.Start.Line != ds[j].Range.Start.Line {
				return ds[i].Range.Start.Line < ds[j].Range.Start.Line
			}
			return ds[i].Range.Start.Character < ds[j].Range.Start.Character
		})
		var lines []string
		for _, d := range ds {
			sev := lspSeverityNames[d.Severity]
			if sev == "" {
				sev = "info"
			}
			src := ""
			if d.Source != "" {
				src = " (" + d.Source + ")"
			}
			lines = append(lines, fmt.Sprintf("%s:%d:%d: %s %s%s", rel, d.Range.Start.Line+1, d.Range.Start.Character+1, sev, d.Message, src))
		}
		return strings.Join(lines, "\n"), nil
	case "definition":
		raw, err := client.call("textDocument/definition", map[string]any{"textDocument": td, "position": pos}, 30*time.Second)
		if err != nil {
			return "", err
		}
		return formatLocations(w, raw, 20), nil
	case "references":
		raw, err := client.call("textDocument/references", map[string]any{
			"textDocument": td, "position": pos,
			"context": map[string]any{"includeDeclaration": true},
		}, 30*time.Second)
		if err != nil {
			return "", err
		}
		return formatLocations(w, raw, 50), nil
	case "hover":
		raw, err := client.call("textDocument/hover", map[string]any{"textDocument": td, "position": pos}, 30*time.Second)
		if err != nil {
			return "", err
		}
		var hov struct {
			Contents struct {
				Value string `json:"value"`
			} `json:"contents"`
		}
		if err := json.Unmarshal(raw, &hov); err != nil {
			return "", err
		}
		if strings.TrimSpace(hov.Contents.Value) == "" {
			return "(no hover information)", nil
		}
		return hov.Contents.Value, nil
	case "symbols":
		raw, err := client.call("textDocument/documentSymbol", map[string]any{"textDocument": td}, 30*time.Second)
		if err != nil {
			return "", err
		}
		var syms []lspSymbol
		if err := json.Unmarshal(raw, &syms); err != nil {
			return "", err
		}
		if len(syms) == 0 {
			return "(no symbols)", nil
		}
		var lines []string
		flattenSymbols(syms, 0, &lines)
		return strings.Join(lines, "\n"), nil
	default:
		return "", fmt.Errorf("unknown lsp action %q (diagnostics, definition, references, hover, symbols)", action)
	}
}

func max0(v int) int {
	if v < 0 {
		return 0
	}
	return v
}
