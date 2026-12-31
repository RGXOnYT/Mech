// tools.go is the filesystem sandbox the agent's file tools run inside.
//
// Security note, the whole point of this file: every model-supplied path goes
// through Workspace.Resolve, which inspects the path components BEFORE joining
// them onto the root. Absolute paths, drive prefixes, UNC paths and ".." are
// refused by construction — not canonicalized-and-hoped, which is how the Rust
// original leaked. Only then is the joined path's real (symlink-resolved)
// form checked against the root.
package mech

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Ceilings on tool output. A model asking for a 2 GiB file gets an error, not
// a hung terminal.
const (
	MaxFileBytes   = 2 << 20 // read/search file cap
	MaxListEntries = 500     // list_files entries
	MaxSearchHits  = 200     // search hits
	MaxReadLines   = 2000    // read_file lines per call
	binarySniff    = 4096    // NUL byte within this many bytes means binary
)

// skipDirs are never walked: VCS metadata, build output, dependency trees.
// Without this a search in a repo spends its whole budget in target/.
var skipDirs = map[string]bool{
	".git": true, "target": true, "node_modules": true, "dist": true,
	"build": true, "__pycache__": true, ".venv": true, "venv": true,
	".next": true, ".svn": true, ".hg": true, ".cache": true,
	".pytest_cache": true, ".mypy_cache": true, ".ruff_cache": true,
}

// Failures the caller may want to distinguish (the approval prompt shows them
// to the operator, so they stay plain and never leak environment detail).
var (
	ErrOutside  = errors.New("path is outside the workspace")
	ErrNotFound = errors.New("no such file")
	ErrIsDir    = errors.New("path is a directory")
	ErrTooLarge = errors.New("file is too large")
	ErrNotText  = errors.New("file is binary, not utf-8 text")
)

// Workspace is a directory tree the tools are allowed to touch.
type Workspace struct {
	root string // canonicalized absolute path
	// Todos is the project's todo list. The tool executor and the window
	// both hold this workspace, so both see the same list.
	Todos *TodoStore

	// Background processes (processes.go), lazily initialized under the lock
	// so a Workspace built by hand in a test still works.
	procsMu sync.Mutex
	procs   map[string]*bgProcess
	procSeq int

	// Browser automation (browser.go) and the LSP client (lsp.go): both
	// lazily started, both killed on runtime close.
	browserMu sync.Mutex
	browser   *browserSession
	lspMu     sync.Mutex
	lsp       *lspClient
}

// NewWorkspace returns a sandbox rooted at dir, which must already exist.
func NewWorkspace(dir string) (*Workspace, error) {
	root, err := canonical(dir)
	if err != nil {
		return nil, fmt.Errorf("workspace root %s: %w", dir, err)
	}
	fi, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("workspace root %s: %w", dir, err)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("workspace root %s is not a directory", dir)
	}
	return &Workspace{root: root, Todos: &TodoStore{}}, nil
}

// Root is the canonicalized workspace root, as shown in the UI.
func (w *Workspace) Root() string { return w.root }

// Resolve maps a model-supplied relative path to an absolute one inside the
// workspace, or refuses. This is the security boundary for every tool.
func (w *Workspace) Resolve(rel string) (string, error) {
	p := strings.ReplaceAll(strings.TrimSpace(rel), `\`, "/")
	switch {
	case p == "":
		return "", fmt.Errorf("%w: (empty path)", ErrOutside)
	case strings.HasPrefix(p, "/"):
		// Absolute POSIX, and UNC `\\server\share` once slashes are normalized.
		return "", fmt.Errorf("%w: %s", ErrOutside, rel)
	case len(p) >= 2 && p[1] == ':':
		// Drive letter: `C:/Windows/win.ini`.
		return "", fmt.Errorf("%w: %s", ErrOutside, rel)
	}
	for _, c := range strings.Split(p, "/") {
		switch {
		case c == "..":
			return "", fmt.Errorf("%w: %s", ErrOutside, rel)
		case isReservedName(c):
			// `NUL`, `COM1`, `CON` … address a device, not a file in the
			// sandbox, and bypass the size/binary checks entirely.
			return "", fmt.Errorf("%w: reserved device name %q", ErrOutside, c)
		}
	}
	joined := filepath.Join(w.root, filepath.FromSlash(p))
	// Defense in depth, and the reason a symlinked *parent* cannot smuggle a
	// new file out: canonicalize the deepest ancestor that exists and require
	// it to sit under the root.
	for probe := joined; ; {
		if real, err := canonical(probe); err == nil {
			if !within(w.root, real) {
				return "", fmt.Errorf("%w: %s", ErrOutside, rel)
			}
			break
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break // hit the volume root without finding anything resolvable
		}
		probe = parent
	}
	return joined, nil
}

// ReadFile returns a text file with 1-based line numbers, "   1| content".
func (w *Workspace) ReadFile(rel string) (string, error) {
	return w.ReadFileRange(rel, 1, 0)
}

// ReadFileRange returns part of a text file, still numbered with the file's
// own line numbers so the model can cite them. offset is 1-based; limit <= 0
// means "up to MaxReadLines". A long file is cut with a note that says where
// to continue, instead of being dumped whole into the context.
func (w *Workspace) ReadFileRange(rel string, offset, limit int) (string, error) {
	full, err := w.Resolve(rel)
	if err != nil {
		return "", err
	}
	text, err := readText(full)
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, rel)
	}
	lines := splitLines(text)
	if len(lines) == 0 {
		return "(empty file)", nil
	}
	if offset < 1 {
		offset = 1
	}
	if limit <= 0 || limit > MaxReadLines {
		limit = MaxReadLines
	}
	if offset > len(lines) {
		return fmt.Sprintf("(no lines at offset %d — the file has %d lines)", offset, len(lines)), nil
	}
	end := offset - 1 + limit
	if end > len(lines) {
		end = len(lines)
	}
	var b strings.Builder
	for i := offset - 1; i < end; i++ {
		fmt.Fprintf(&b, "%4d| %s\n", i+1, lines[i])
	}
	if end < len(lines) {
		fmt.Fprintf(&b, "… (%d more lines — read from line %d)\n", len(lines)-end, end+1)
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// ReadRaw returns a text file as it is, without line numbers. The approval
// preview needs the content the tool would replace, not the numbered view
// the model reads.
func (w *Workspace) ReadRaw(rel string) (string, error) {
	path, err := w.Resolve(rel)
	if err != nil {
		return "", err
	}
	text, err := readText(path)
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, rel)
	}
	return text, nil
}

// WriteFile creates or overwrites a file, creating parent dirs. The caller
// gates this behind approval.
func (w *Workspace) WriteFile(rel, content string) (string, error) {
	full, err := w.Resolve(rel)
	if err != nil {
		return "", err
	}
	if len(content) > MaxFileBytes {
		// A model that pastes a whole repository into one call gets an
		// error, not a file nobody can open.
		return "", fmt.Errorf("%w: %d bytes is over the %d byte limit", ErrTooLarge, len(content), MaxFileBytes)
	}
	_, statErr := os.Stat(full)
	existed := statErr == nil
	if existed {
		if fi, err := os.Stat(full); err == nil && fi.IsDir() {
			return "", fmt.Errorf("%w: %s", ErrIsDir, rel)
		}
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		return "", err
	}
	verb := "Created"
	if existed {
		verb = "Updated"
	}
	return fmt.Sprintf("%s %s (%d bytes)", verb, w.rel(full), len(content)), nil
}

// FormatFile runs the project's formatter over one file: gofmt for Go,
// prettier for the web/data extensions, ruff (or black) for Python,
// rustfmt for Rust. A missing formatter is a named error, not a silent
// pass — the model should know formatting did not happen.
func (w *Workspace) FormatFile(rel string) (string, error) {
	full, err := w.Resolve(rel)
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(full)
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrNotFound, rel)
	}
	if fi.IsDir() {
		return "", fmt.Errorf("%w: %s", ErrIsDir, rel)
	}
	ext := strings.ToLower(filepath.Ext(full))
	var name string
	var args []string
	need := func(candidates ...string) (string, bool) {
		for _, c := range candidates {
			if p, err := exec.LookPath(c); err == nil {
				return p, true
			}
		}
		return "", false
	}
	switch ext {
	case ".go":
		name, args = "gofmt", []string{"-w", full}
	case ".py":
		if p, ok := need("ruff"); ok {
			name, args = p, []string{"format", full}
		} else if p, ok := need("black"); ok {
			name, args = p, []string{full}
		} else {
			return "", fmt.Errorf("no Python formatter found (install ruff or black) for %s", rel)
		}
	case ".js", ".jsx", ".ts", ".tsx", ".json", ".md", ".markdown", ".html", ".css", ".scss", ".yaml", ".yml", ".vue", ".svelte":
		p, ok := need("prettier")
		if !ok {
			return "", fmt.Errorf("prettier not found for %s (npm i -g prettier, or npx prettier)", rel)
		}
		name, args = p, []string{"--write", full}
	case ".rs":
		name, args = "rustfmt", []string{full}
	default:
		return "", fmt.Errorf("no formatter configured for %s files (%s)", ext, rel)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = w.root
	out, err := cmd.CombinedOutput()
	text := clipOutput(string(out))
	if ctx.Err() == context.DeadlineExceeded {
		return "", fmt.Errorf("%s timed out on %s", filepath.Base(name), rel)
	}
	if err != nil {
		if text != "" {
			return "", fmt.Errorf("%s failed: %v\n%s", filepath.Base(name), err, text)
		}
		return "", fmt.Errorf("%s failed: %v", filepath.Base(name), err)
	}
	fi, err = os.Stat(full)
	if err != nil {
		return "", err
	}
	summary := fmt.Sprintf("formatted %s with %s (%d bytes)", rel, filepath.Base(name), fi.Size())
	if text != "" {
		summary += "\n" + text
	}
	return summary, nil
}

// EditFile replaces a snippet in a file. The old text must be unique unless
// replaceAll is set: an ambiguous match is refused rather than guessed at,
// because a wrong guess rewrites the wrong lines.
func (w *Workspace) EditFile(rel, oldText, newText string, replaceAll bool) (string, error) {
	full, err := w.Resolve(rel)
	if err != nil {
		return "", err
	}
	if oldText == "" {
		return "", errors.New("old_text is empty — there is nothing to replace")
	}
	body, err := readText(full)
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, rel)
	}
	updated, count, err := applyEdit(body, oldText, newText, replaceAll)
	if err != nil {
		return "", fmt.Errorf("%s: %w", rel, err)
	}
	if err := os.WriteFile(full, []byte(updated), 0o644); err != nil {
		return "", err
	}
	if count == 1 {
		return fmt.Sprintf("Edited %s (1 replacement)", w.rel(full)), nil
	}
	return fmt.Sprintf("Edited %s (%d replacements)", w.rel(full), count), nil
}

// applyEdit performs the replacement on a file body and reports how many
// places matched.
//
// A model copies the old text out of read_file, which shows \n even in a CRLF
// file, so the CRLF form is tried when the plain one is not found. The file's
// own line endings survive the edit.
func applyEdit(body, oldText, newText string, replaceAll bool) (string, int, error) {
	if oldText == "" {
		return "", 0, errors.New("old_text is empty — there is nothing to replace")
	}
	old, updated := oldText, newText
	count := strings.Count(body, old)
	if count == 0 && strings.Contains(body, "\r\n") {
		old = toCRLF(oldText)
		updated = toCRLF(newText)
		count = strings.Count(body, old)
	}
	// A model often copies old_text straight from read_file, line-number
	// prefixes included. When the exact text is absent, retry after removing
	// the "  12| " prefixes (and do the same for new_text if it carries them).
	if count == 0 {
		if stripped, ok := stripReadLineNumbers(oldText); ok {
			old = stripped
			updated = newText
			if s, okNew := stripReadLineNumbers(newText); okNew {
				updated = s
			}
			count = strings.Count(body, old)
			if count == 0 && strings.Contains(body, "\r\n") {
				old = toCRLF(old)
				updated = toCRLF(updated)
				count = strings.Count(body, old)
			}
		}
	}
	switch {
	case count == 0:
		return "", 0, errors.New("old_text was not found in the file")
	case count > 1 && !replaceAll:
		return "", count, fmt.Errorf("old_text appears %d times — include more context or set replace_all", count)
	}
	n := 1
	if replaceAll {
		n = -1
	}
	return strings.Replace(body, old, updated, n), count, nil
}

// stripReadLineNumbers removes the "  12| " prefixes that read_file adds when
// every non-empty line carries one, matching the read_file format "%4d| ".
// The second result reports whether the text was numbered.
func stripReadLineNumbers(s string) (string, bool) {
	if s == "" {
		return s, false
	}
	lines := strings.Split(s, "\n")
	numbered := 0
	out := make([]string, len(lines))
	for i, line := range lines {
		trimmed := strings.TrimSuffix(line, "\r")
		raw := trimmed
		// Tolerate a little extra leading padding: read_file emits %4d| .
		body, ok := cutLineNumberPrefix(raw)
		if !ok {
			if strings.TrimSpace(raw) == "" {
				out[i] = trimmed
				continue
			}
			return s, false
		}
		numbered++
		out[i] = body
	}
	if numbered == 0 {
		return s, false
	}
	return strings.Join(out, "\n"), true
}

func cutLineNumberPrefix(line string) (string, bool) {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	start := i
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	if i == start || i >= len(line) || line[i] != '|' {
		return "", false
	}
	i++
	if i < len(line) && line[i] == ' ' {
		i++
	}
	return line[i:], true
}

// toCRLF normalizes text to CRLF line endings.
func toCRLF(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\n", "\r\n")
}

// Dir lists one directory: subdirectories first, then files with their sizes.
// It is the tool for "what is in here", where list_files is for "what files
// exist anywhere under here".
func (w *Workspace) Dir(rel string) (string, error) {
	full, err := w.Resolve(rel)
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(full)
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrNotFound, rel)
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("%w: %s", ErrIsDir, rel)
	}
	entries, err := os.ReadDir(full)
	if err != nil {
		return "", err
	}
	var dirs, files []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			if skipDirs[strings.ToLower(name)] {
				continue
			}
			dirs = append(dirs, name+"/")
			continue
		}
		size := int64(0)
		if info, err := e.Info(); err == nil {
			size = info.Size()
		}
		files = append(files, fmt.Sprintf("%s\t%d bytes", name, size))
	}
	if len(dirs) == 0 && len(files) == 0 {
		return fmt.Sprintf("%s is empty", w.rel(full)), nil
	}
	out := fmt.Sprintf("%d items in %s", len(dirs)+len(files), w.rel(full))
	if len(dirs) > 0 {
		out += "\ndirectories:\n  " + strings.Join(dirs, "\n  ")
	}
	if len(files) > 0 {
		out += "\nfiles:\n  " + strings.Join(files, "\n  ")
	}
	return out, nil
}

// ReadMany reads several files in one call, each with its own numbered
// lines. Reading three files is one round-trip, not three.
func (w *Workspace) ReadMany(paths []string) (string, error) {
	if len(paths) == 0 {
		return "", errors.New("no paths to read")
	}
	var b strings.Builder
	for _, p := range paths {
		body, err := w.ReadFileRange(p, 1, 0)
		if err != nil {
			fmt.Fprintf(&b, "--- %s ---\nerror: %v\n", p, err)
			continue
		}
		fmt.Fprintf(&b, "--- %s ---\n%s\n", p, body)
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// EditSpec is one edit in a multi-file edit.
type EditSpec struct {
	Path       string
	OldText    string
	NewText    string
	ReplaceAll bool
}

// EditMany applies several edits, one file each. Every edit is checked
// before any of them is written, so a bad edit in the list cannot leave the
// workspace half-edited.
func (w *Workspace) EditMany(edits []EditSpec) (string, error) {
	if len(edits) == 0 {
		return "", errors.New("no edits to apply")
	}
	type pending struct {
		path    string
		body    string
		updated string
		count   int
	}
	var plan []pending
	for _, e := range edits {
		full, err := w.Resolve(e.Path)
		if err != nil {
			return "", err
		}
		body, err := readText(full)
		if err != nil {
			return "", fmt.Errorf("%w: %s", err, e.Path)
		}
		updated, count, err := applyEdit(body, e.OldText, e.NewText, e.ReplaceAll)
		if err != nil {
			return "", fmt.Errorf("%s: %w", e.Path, err)
		}
		plan = append(plan, pending{path: full, body: body, updated: updated, count: count})
	}
	var b strings.Builder
	for _, p := range plan {
		if err := os.WriteFile(p.path, []byte(p.updated), 0o644); err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "Edited %s (%d replacement(s))\n", w.rel(p.path), p.count)
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// DeleteMany removes several files. Directories are only removed when they
// are empty, so a stray path can never take a tree with it.
func (w *Workspace) DeleteMany(paths []string) (string, error) {
	if len(paths) == 0 {
		return "", errors.New("no paths to delete")
	}
	var b strings.Builder
	for _, p := range paths {
		full, err := w.Resolve(p)
		if err != nil {
			return "", err
		}
		fi, err := os.Stat(full)
		if err != nil {
			fmt.Fprintf(&b, "%s: not there\n", p)
			continue
		}
		if fi.IsDir() {
			entries, err := os.ReadDir(full)
			if err != nil {
				return "", err
			}
			if len(entries) > 0 {
				fmt.Fprintf(&b, "%s: not empty, left alone\n", p)
				continue
			}
			if err := os.Remove(full); err != nil {
				return "", err
			}
			fmt.Fprintf(&b, "Removed directory %s\n", p)
			continue
		}
		if err := os.Remove(full); err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "Deleted %s\n", p)
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// ListFiles lists relative file paths under subdir (the root when empty), one
// per line, capped at MaxListEntries.
func (w *Workspace) ListFiles(subdir string) (string, error) {
	base := w.root
	if s := strings.TrimSpace(subdir); s != "" {
		p, err := w.Resolve(s)
		if err != nil {
			return "", err
		}
		base = p
	}
	files := w.walk(base, MaxListEntries)
	if len(files) == 0 {
		return "no files (empty workspace)", nil
	}
	out := strings.Join(files, "\n")
	if len(files) >= MaxListEntries {
		out += fmt.Sprintf("\n… (capped at %d entries)", MaxListEntries)
	}
	return out, nil
}

// Search is a case-insensitive substring search over workspace text files.
// Hits render as "path:line: text", capped at MaxSearchHits.
//
// ponytail: O(files x lines) per query with no index. Fine for one
// repo-sized tree; add an inverted index if search latency ever matters.
func (w *Workspace) Search(query string) (string, error) {
	return w.SearchIn(query, "", "")
}

// SearchIn searches under subdir (the whole tree when empty) and keeps only
// the files matching include — a glob such as "*.go", or a comma-separated
// list of them.
func (w *Workspace) SearchIn(query, subdir, include string) (string, error) {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return "", errors.New("empty search query")
	}
	files, err := w.filesIn(subdir)
	if err != nil {
		return "", err
	}
	var hits []string
	truncated := false
	for _, rel := range files {
		if !matchInclude(rel, include) {
			continue
		}
		// Resolve validates the sandbox: a symlinked file pointing outside
		// must not be followed here (readText would follow it).
		full, err := w.Resolve(rel)
		if err != nil {
			continue
		}
		text, err := readText(full)
		if err != nil {
			continue // binary, oversized, unreadable: not a text file
		}
		for i, line := range splitLines(text) {
			if strings.Contains(strings.ToLower(line), needle) {
				hits = append(hits, fmt.Sprintf("%s:%d: %s", rel, i+1, strings.TrimSpace(line)))
				if len(hits) >= MaxSearchHits {
					truncated = true
					break
				}
			}
		}
		if truncated {
			break
		}
	}
	if len(hits) == 0 {
		return fmt.Sprintf("no matches for %q", needle), nil
	}
	out := strings.Join(hits, "\n")
	if truncated {
		out += fmt.Sprintf("\n… (capped at %d hits)", MaxSearchHits)
	}
	return out, nil
}

// Grep searches workspace text files with a regular expression. Hits render
// as "path:line: text", capped at MaxSearchHits.
//
// ignoreCase wraps the pattern in a case-insensitive group instead of
// lowercasing the text, so the pattern's own classes still work.
func (w *Workspace) Grep(pattern, subdir, include string, ignoreCase bool) (string, error) {
	pat := strings.TrimSpace(pattern)
	if pat == "" {
		return "", errors.New("empty grep pattern")
	}
	expr := pat
	if ignoreCase {
		expr = "(?i:" + pat + ")"
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return "", fmt.Errorf("invalid pattern %q: %w", pat, err)
	}
	files, err := w.filesIn(subdir)
	if err != nil {
		return "", err
	}
	var hits []string
	truncated := false
	for _, rel := range files {
		if !matchInclude(rel, include) {
			continue
		}
		full, err := w.Resolve(rel)
		if err != nil {
			continue
		}
		text, err := readText(full)
		if err != nil {
			continue
		}
		for i, line := range splitLines(text) {
			if re.MatchString(line) {
				hits = append(hits, fmt.Sprintf("%s:%d: %s", rel, i+1, strings.TrimSpace(line)))
				if len(hits) >= MaxSearchHits {
					truncated = true
					break
				}
			}
		}
		if truncated {
			break
		}
	}
	if len(hits) == 0 {
		return fmt.Sprintf("no matches for %q", pat), nil
	}
	out := strings.Join(hits, "\n")
	if truncated {
		out += fmt.Sprintf("\n… (capped at %d hits)", MaxSearchHits)
	}
	return out, nil
}

// Glob lists the workspace files whose path matches a pattern. "**" spans
// directories ("src/**/*.go"); a pattern with no slash matches the file name
// at any depth ("*.go").
func (w *Workspace) Glob(pattern, subdir string) (string, error) {
	pat := strings.TrimSpace(strings.ReplaceAll(pattern, `\`, "/"))
	if pat == "" {
		return "", errors.New("empty glob pattern")
	}
	re, err := globRegexp(pat)
	if err != nil {
		return "", fmt.Errorf("invalid pattern %q: %w", pat, err)
	}
	files, err := w.filesIn(subdir)
	if err != nil {
		return "", err
	}
	var matches []string
	for _, rel := range files {
		if !re.MatchString(rel) {
			continue
		}
		matches = append(matches, rel)
		if len(matches) >= MaxListEntries {
			break
		}
	}
	if len(matches) == 0 {
		return fmt.Sprintf("no files match %q", pat), nil
	}
	out := strings.Join(matches, "\n")
	if len(matches) >= MaxListEntries {
		out += fmt.Sprintf("\n… (capped at %d entries)", MaxListEntries)
	}
	return out, nil
}

// filesIn lists the workspace files under subdir (the whole tree when it is
// empty), as slash-separated paths relative to the root.
func (w *Workspace) filesIn(subdir string) ([]string, error) {
	base := w.root
	if s := strings.TrimSpace(subdir); s != "" {
		p, err := w.Resolve(s)
		if err != nil {
			return nil, err
		}
		base = p
	}
	return w.walk(base, 0), nil
}

// matchInclude reports whether a path passes an include filter. The filter is
// a glob ("*.go", "src/**/*.ts"); a comma-separated list means "any of them".
func matchInclude(rel, include string) bool {
	include = strings.TrimSpace(strings.ReplaceAll(include, `\`, "/"))
	if include == "" {
		return true
	}
	for _, part := range strings.Split(include, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		re, err := globRegexp(part)
		if err != nil {
			continue
		}
		if re.MatchString(rel) || re.MatchString(path.Base(rel)) {
			return true
		}
	}
	return false
}

// globRegexp compiles a glob into a regexp. "**" spans directory separators,
// "*" and "?" do not, and a pattern with no slash matches at any depth.
func globRegexp(pattern string) (*regexp.Regexp, error) {
	pattern = strings.TrimSpace(strings.ReplaceAll(pattern, `\`, "/"))
	pattern = strings.TrimPrefix(pattern, "./")
	pattern = strings.TrimPrefix(pattern, "/")
	if pattern == "" {
		return nil, errors.New("empty pattern")
	}
	if !strings.Contains(pattern, "/") {
		pattern = "**/" + pattern
	}
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); {
		switch {
		case strings.HasPrefix(pattern[i:], "**/"):
			b.WriteString("(?:[^/]+/)*")
			i += 3
		case strings.HasPrefix(pattern[i:], "**"):
			b.WriteString(".*")
			i += 2
		case pattern[i] == '*':
			b.WriteString("[^/]*")
			i++
		case pattern[i] == '?':
			b.WriteString("[^/]")
			i++
		default:
			b.WriteString(regexp.QuoteMeta(string(pattern[i])))
			i++
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// walk returns workspace-relative, slash-separated paths of regular files
// under base, skipping skipDirs. limit <= 0 means no limit. WalkDir does not
// follow symlinks, so a link out of the workspace is listed but never
// descended.
func (w *Workspace) walk(base string, limit int) []string {
	var out []string
	_ = filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable subtree: keep listing the rest
		}
		if d.IsDir() {
			if path != base && skipDirs[strings.ToLower(d.Name())] {
				return fs.SkipDir
			}
			return nil
		}
		if limit > 0 && len(out) >= limit {
			return fs.SkipAll
		}
		if rel, err := filepath.Rel(w.root, path); err == nil {
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return out
}

// readText reads a regular file as text, refusing directories, oversized files
// and binaries (NUL byte in the first binarySniff bytes).
func readText(full string) (string, error) {
	fi, err := os.Stat(full)
	if err != nil {
		return "", ErrNotFound
	}
	if fi.IsDir() {
		return "", ErrIsDir
	}
	if fi.Size() > MaxFileBytes {
		return "", ErrTooLarge
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	if bytes.IndexByte(raw[:min(len(raw), binarySniff)], 0) >= 0 {
		return "", ErrNotText
	}
	return string(raw), nil
}

func splitLines(text string) []string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	return lines
}

// canonical resolves symlinks (including a missing-path error, which callers
// use as "does not exist yet") and strips the Windows \\?\ prefix Go adds.
func canonical(path string) (string, error) {
	// Windows APIs inside EvalSymlinks reject forward slashes in some forms;
	// Clean/FromSlash normalises pasted paths before resolving symlinks.
	s, err := filepath.EvalSymlinks(filepath.FromSlash(filepath.Clean(path)))
	if err != nil {
		return "", err
	}
	return strings.TrimPrefix(s, `\\?\`), nil
}

// within reports whether p is root or sits under it. filepath.Rel, not string
// prefix, so `C:\ws` never matches `C:\ws-other`.
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// isReservedName reports whether a path component names a Windows device
// (`NUL`, `CON`, `COM1`, …), optionally with an extension (`NUL.txt` still is).
func isReservedName(c string) bool {
	if i := strings.IndexByte(c, '.'); i >= 0 {
		c = c[:i]
	}
	c = strings.ToUpper(c)
	switch c {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(c) == 4 && strings.HasPrefix(c, "COM") || len(c) == 4 && strings.HasPrefix(c, "LPT") {
		return c[3] >= '1' && c[3] <= '9'
	}
	return false
}

func (w *Workspace) rel(path string) string {
	if r, err := filepath.Rel(w.root, path); err == nil {
		return filepath.ToSlash(r)
	}
	return filepath.ToSlash(path)
}
