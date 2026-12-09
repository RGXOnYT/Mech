package mech

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testWS(t *testing.T) *Workspace {
	t.Helper()
	ws, err := NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatalf("NewWorkspace: %v", err)
	}
	return ws
}

func TestReadWriteRoundTrip(t *testing.T) {
	ws := testWS(t)
	msg, err := ws.WriteFile("src/deep/note.txt", "alpha\nbeta\n")
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if !strings.HasPrefix(msg, "Created") {
		t.Errorf("first write should report Created: %q", msg)
	}
	if _, err := ws.WriteFile("src/deep/note.txt", "alpha\nbeta\ngamma\n"); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	got, err := ws.ReadFile("src/deep/note.txt")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(got, "beta") {
		t.Errorf("content missing: %q", got)
	}
	// Numbered lines so the model can cite positions.
	if !strings.Contains(got, "   1| alpha") {
		t.Errorf("expected 1-based numbered lines, got: %q", got)
	}
	if !strings.Contains(got, "   3| gamma") {
		t.Errorf("expected line 3 to be gamma, got: %q", got)
	}
}

func TestResolveRefusesHostilePaths(t *testing.T) {
	ws := testWS(t)
	hostile := []string{
		"../outside.txt",
		"..\\outside.txt",
		"a/../../outside.txt",
		"..",
		"",
		"   ",
		"/etc/passwd",
		`C:\Windows\win.ini`,
		"C:/Windows/win.ini",
		`\\server\share\evil.txt`,
		`//server/share/evil.txt`,
		"NUL",
		"logs/CON.txt",
		"sub/COM1",
	}
	for _, h := range hostile {
		if _, err := ws.Resolve(h); !errors.Is(err, ErrOutside) {
			t.Errorf("Resolve(%q) = %v, want ErrOutside", h, err)
		}
	}
}

func TestReadWriteRefuseTraversal(t *testing.T) {
	ws := testWS(t)
	if _, err := ws.ReadFile("../../../Windows/win.ini"); !errors.Is(err, ErrOutside) {
		t.Errorf("read traversal = %v, want ErrOutside", err)
	}
	if _, err := ws.WriteFile("../../../evil.txt", "pwned"); !errors.Is(err, ErrOutside) {
		t.Errorf("write traversal = %v, want ErrOutside", err)
	}
	// Nothing may have escaped the temp workspace's parent.
	if _, err := os.Stat(filepath.Join(filepath.Dir(ws.Root()), "evil.txt")); !os.IsNotExist(err) {
		t.Errorf("traversal wrote outside the workspace")
	}
}

func TestListFilesSkipsVCSAndBuildDirs(t *testing.T) {
	ws := testWS(t)
	for _, f := range []string{
		"src/main.go",
		".git/config",
		"target/debug/junk.bin",
		"node_modules/pkg/index.js",
		"__pycache__/x.pyc",
		"README.md",
	} {
		if _, err := ws.WriteFile(f, "x"); err != nil {
			t.Fatalf("write %s: %v", f, err)
		}
	}
	got, err := ws.ListFiles("")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	for _, want := range []string{"src/main.go", "README.md"} {
		if !strings.Contains(got, want) {
			t.Errorf("listing missing %q: %q", want, got)
		}
	}
	for _, skip := range []string{".git", "target", "node_modules", "__pycache__"} {
		if strings.Contains(got, skip) {
			t.Errorf("listing walked %q: %q", skip, got)
		}
	}
}

func TestReadRefusesDirectoryBinaryAndOversize(t *testing.T) {
	ws := testWS(t)
	if _, err := ws.WriteFile("dir/keep.txt", "x"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := ws.ReadFile("dir"); !errors.Is(err, ErrIsDir) {
		t.Errorf("read dir = %v, want ErrIsDir", err)
	}
	if _, err := ws.ReadFile("nope.txt"); !errors.Is(err, ErrNotFound) {
		t.Errorf("read missing = %v, want ErrNotFound", err)
	}
	if err := os.WriteFile(filepath.Join(ws.Root(), "blob.bin"), []byte("ab\x00cd"), 0o644); err != nil {
		t.Fatalf("seed binary: %v", err)
	}
	if _, err := ws.ReadFile("blob.bin"); !errors.Is(err, ErrNotText) {
		t.Errorf("read binary = %v, want ErrNotText", err)
	}
	big := make([]byte, MaxFileBytes+1)
	if err := os.WriteFile(filepath.Join(ws.Root(), "big.bin"), big, 0o644); err != nil {
		t.Fatalf("seed big: %v", err)
	}
	if _, err := ws.ReadFile("big.bin"); !errors.Is(err, ErrTooLarge) {
		t.Errorf("read oversize = %v, want ErrTooLarge", err)
	}
}

func TestSymlinkEscapeIsRefused(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("s3cret"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	ws := testWS(t)
	if err := os.Symlink(outside, filepath.Join(ws.Root(), "link")); err != nil {
		t.Skipf("symlinks unavailable on this host: %v", err)
	}
	// Reading through the link must not leak the outside file.
	if _, err := ws.ReadFile("link/secret.txt"); !errors.Is(err, ErrOutside) {
		t.Errorf("symlink read escape = %v, want ErrOutside", err)
	}
	// Writing through the link must not plant a file outside the root. This is
	// the case a canonicalize-only-when-exists check leaks: the target does not
	// exist yet, so there is nothing to canonicalize.
	if _, err := ws.WriteFile("link/planted.txt", "pwned"); !errors.Is(err, ErrOutside) {
		t.Errorf("symlink write escape = %v, want ErrOutside", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "planted.txt")); !os.IsNotExist(err) {
		t.Error("planted a file outside the workspace")
	}
}

// A write is bounded like a read: a model that pastes a whole repository into
// one call gets an error, not an unopenable file.
func TestWriteRefusesOversizeContent(t *testing.T) {
	ws := testWS(t)
	huge := strings.Repeat("x", MaxFileBytes+1)
	if _, err := ws.WriteFile("huge.txt", huge); !errors.Is(err, ErrTooLarge) {
		t.Errorf("write of %d bytes = %v, want ErrTooLarge", len(huge), err)
	}
	if _, err := os.Stat(filepath.Join(ws.Root(), "huge.txt")); !os.IsNotExist(err) {
		t.Error("the oversize file was written anyway")
	}
}

func TestSearchIsCaseInsensitiveAndCapped(t *testing.T) {
	ws := testWS(t)
	if _, err := ws.WriteFile("a.txt", "Hello World\nnothing here\n"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ws.Root(), "skip.bin"), []byte("hello\x00"), 0o644); err != nil {
		t.Fatalf("seed binary: %v", err)
	}
	hits, err := ws.Search("HELLO")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if !strings.Contains(hits, "a.txt:1:") {
		t.Errorf("expected a.txt:1 hit, got %q", hits)
	}
	if strings.Contains(hits, "skip.bin") {
		t.Errorf("search spewed a binary: %q", hits)
	}
	miss, err := ws.Search("zzznotfound")
	if err != nil {
		t.Fatalf("search miss: %v", err)
	}
	if !strings.HasPrefix(miss, "no matches") {
		t.Errorf("expected no-matches text, got %q", miss)
	}
	if _, err := ws.Search("  "); err == nil {
		t.Error("empty query must be refused")
	}
}

// The filters are what keep a search inside the part of the tree the caller
// cares about: a folder and a file glob.
func TestSearchInRespectsPathAndInclude(t *testing.T) {
	ws := testWS(t)
	for f, body := range map[string]string{
		"src/main.go":   "needle in go\n",
		"src/util.go":   "needle in util\n",
		"docs/notes.md": "needle in docs\n",
	} {
		if _, err := ws.WriteFile(f, body); err != nil {
			t.Fatalf("seed %s: %v", f, err)
		}
	}

	hits, err := ws.SearchIn("needle", "src", "")
	if err != nil {
		t.Fatalf("search in dir: %v", err)
	}
	if strings.Contains(hits, "docs/notes.md") {
		t.Errorf("the path filter was ignored: %q", hits)
	}
	if !strings.Contains(hits, "src/main.go") {
		t.Errorf("expected src/main.go: %q", hits)
	}

	hits, err = ws.SearchIn("needle", "", "*.go")
	if err != nil {
		t.Fatalf("search with filter: %v", err)
	}
	if strings.Contains(hits, "docs/notes.md") {
		t.Errorf("the include filter was ignored: %q", hits)
	}
	if !strings.Contains(hits, "src/util.go") {
		t.Errorf("expected src/util.go: %q", hits)
	}
}

// Grep is the regex search: it must find patterns a substring search cannot.
func TestGrepMatchesRegularExpressions(t *testing.T) {
	ws := testWS(t)
	if _, err := ws.WriteFile("src/a.go", "func Alpha() {}\nfunc beta() {}\n"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := ws.WriteFile("docs/b.md", "func Gamma() {}\n"); err != nil {
		t.Fatalf("seed: %v", err)
	}

	hits, err := ws.Grep(`func \w+\(\)`, "", "", false)
	if err != nil {
		t.Fatalf("grep: %v", err)
	}
	if !strings.Contains(hits, "src/a.go:1:") || !strings.Contains(hits, "docs/b.md:1:") {
		t.Errorf("grep missed a match: %q", hits)
	}

	// Case sensitivity is a choice, and the default has to be one.
	hits, err = ws.Grep("ALPHA", "", "", false)
	if err != nil {
		t.Fatalf("grep: %v", err)
	}
	if !strings.HasPrefix(hits, "no matches") {
		t.Errorf("a case-sensitive grep matched: %q", hits)
	}
	hits, err = ws.Grep("ALPHA", "", "", true)
	if err != nil {
		t.Fatalf("grep: %v", err)
	}
	if !strings.Contains(hits, "src/a.go:1:") {
		t.Errorf("ignore_case did not match: %q", hits)
	}

	// A broken pattern is an error, not an empty result.
	if _, err := ws.Grep("func(", "", "", false); err == nil {
		t.Error("an invalid regex must be refused")
	}
	if _, err := ws.Grep("  ", "", "", false); err == nil {
		t.Error("an empty pattern must be refused")
	}
}

// Glob finds files by name pattern, including across directories.
func TestGlobFindsFilesByPattern(t *testing.T) {
	ws := testWS(t)
	for _, f := range []string{"main.go", "src/app.go", "src/deep/util.go", "README.md"} {
		if _, err := ws.WriteFile(f, "x"); err != nil {
			t.Fatalf("seed %s: %v", f, err)
		}
	}

	got, err := ws.Glob("**/*.go", "")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	for _, want := range []string{"main.go", "src/app.go", "src/deep/util.go"} {
		if !strings.Contains(got, want) {
			t.Errorf("glob missed %q: %q", want, got)
		}
	}
	if strings.Contains(got, "README.md") {
		t.Errorf("glob matched a non-go file: %q", got)
	}

	// A pattern with no slash matches the name at any depth.
	got, err = ws.Glob("*.md", "")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	if !strings.Contains(got, "README.md") || strings.Contains(got, "main.go") {
		t.Errorf("name glob is wrong: %q", got)
	}

	// A folder narrows the search.
	got, err = ws.Glob("**/*.go", "src")
	if err != nil {
		t.Fatalf("glob in dir: %v", err)
	}
	if strings.Contains(got, "\nmain.go") {
		t.Errorf("the folder filter was ignored: %q", got)
	}

	miss, err := ws.Glob("**/*.rs", "")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	if !strings.HasPrefix(miss, "no files match") {
		t.Errorf("expected no-match text, got %q", miss)
	}
}

// An edit must change exactly what was asked for: one place, or every place
// when the model says so.
func TestEditFileReplacesText(t *testing.T) {
	ws := testWS(t)
	if _, err := ws.WriteFile("a.txt", "alpha\nbeta\ngamma\n"); err != nil {
		t.Fatalf("seed: %v", err)
	}

	msg, err := ws.EditFile("a.txt", "beta", "BETA", false)
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	if !strings.Contains(msg, "Edited") {
		t.Errorf("edit message = %q", msg)
	}
	body, err := ws.ReadRaw("a.txt")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if body != "alpha\nBETA\ngamma\n" {
		t.Errorf("file = %q", body)
	}

	// An ambiguous match is refused, not guessed at.
	if _, err := ws.WriteFile("b.txt", "x\nx\n"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := ws.EditFile("b.txt", "x", "y", false); err == nil {
		t.Error("an ambiguous edit must be refused")
	}
	if _, err := ws.EditFile("b.txt", "y", "z", false); err == nil {
		t.Error("an edit of text that is not there must be refused")
	}
	if _, err := ws.EditFile("b.txt", "", "y", false); err == nil {
		t.Error("an empty old_text must be refused")
	}

	// replace_all does what it says.
	if _, err := ws.EditFile("b.txt", "x", "y", true); err != nil {
		t.Fatalf("replace all: %v", err)
	}
	body, _ = ws.ReadRaw("b.txt")
	if body != "y\ny\n" {
		t.Errorf("replace_all left %q", body)
	}

	// The sandbox still holds.
	if _, err := ws.EditFile("../escape.txt", "a", "b", false); !errors.Is(err, ErrOutside) {
		t.Errorf("edit outside the workspace = %v, want ErrOutside", err)
	}
}

// A model copies text out of read_file, which shows \n even in a CRLF file.
// The edit must still land, and the file must keep its own line endings.
func TestEditFileKeepsCRLFLineEndings(t *testing.T) {
	ws := testWS(t)
	if err := os.WriteFile(filepath.Join(ws.Root(), "crlf.txt"), []byte("one\r\ntwo\r\nthree\r\n"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := ws.EditFile("crlf.txt", "two", "TWO", false); err != nil {
		t.Fatalf("edit: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(ws.Root(), "crlf.txt"))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(raw) != "one\r\nTWO\r\nthree\r\n" {
		t.Errorf("file = %q, want the CRLF endings kept", string(raw))
	}
}

// A long file is paged, not dumped: the model gets numbers it can cite and a
// note about what is left.
func TestReadFileRangePagesThroughALongFile(t *testing.T) {
	ws := testWS(t)
	var b strings.Builder
	for i := 1; i <= 30; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	if _, err := ws.WriteFile("long.txt", b.String()); err != nil {
		t.Fatalf("seed: %v", err)
	}

	got, err := ws.ReadFileRange("long.txt", 10, 5)
	if err != nil {
		t.Fatalf("read range: %v", err)
	}
	if !strings.Contains(got, "  10| line 10") || !strings.Contains(got, "  14| line 14") {
		t.Errorf("range = %q", got)
	}
	if strings.Contains(got, "  15| line 15") {
		t.Errorf("the range ran past its limit: %q", got)
	}
	if !strings.Contains(got, "more lines") {
		t.Errorf("the truncation note is missing: %q", got)
	}

	// Past the end: an answer, not an error.
	got, err = ws.ReadFileRange("long.txt", 900, 5)
	if err != nil {
		t.Fatalf("read past the end: %v", err)
	}
	if !strings.Contains(got, "no lines at offset") {
		t.Errorf("past-the-end read = %q", got)
	}
}
