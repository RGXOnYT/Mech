package mech

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// File snapshots, in the OpenCode shape: before a mutating file tool runs,
// the current content of every file it is about to touch is copied aside,
// so /undo can put the workspace back exactly as it was. Capturing covers
// the file tools (write/edit/delete); shell and git commands can change
// anything, so no snapshot promises to undo them.
const maxSnapshots = 20

type snapFile struct {
	Rel     string `json:"rel"`
	Existed bool   `json:"existed"`
	IsDir   bool   `json:"isDir,omitempty"`
	Backup  string `json:"backup,omitempty"`
}

type snapManifest struct {
	Created string     `json:"created"`
	Tool    string     `json:"tool"`
	Files   []snapFile `json:"files"`
}

func snapshotWorkspaceDir(ws *Workspace) (string, bool) {
	dir, ok := profileDir()
	if !ok || ws == nil {
		return "", false
	}
	sum := sha256.Sum256([]byte(filepath.Clean(ws.Root())))
	return filepath.Join(dir, "snapshots", fmt.Sprintf("%x", sum[:8])), true
}

// CaptureSnapshot stores the current state of rels (each workspace-relative)
// that tool touched, under one timestamped directory. It is best-effort by
// design: the caller ignores the error, because a failed snapshot must
// never block an approved tool call.
func CaptureSnapshot(ws *Workspace, tool string, rels []string) error {
	return captureSnapshot(ws, tool, rels, "undo", true)
}

// captureSnapshot stores rels under stack ("undo" for tool edits, "redo"
// for the state an undo captured). clearRedo wipes the redo stack: any
// new edit invalidates the redo future, editor-style.
func captureSnapshot(ws *Workspace, tool string, rels []string, stack string, clearRedo bool) error {
	root, ok := snapshotWorkspaceDir(ws)
	if !ok {
		return fmt.Errorf("no profile directory")
	}
	root = filepath.Join(root, stack)
	seen := map[string]bool{}
	var uniq []string
	for _, rel := range rels {
		if rel == "" || seen[rel] {
			continue
		}
		seen[rel] = true
		uniq = append(uniq, rel)
	}
	if len(uniq) == 0 {
		return nil
	}
	var rnd [4]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	dir := filepath.Join(root, fmt.Sprintf("%d-%s", time.Now().UnixMilli(), hex.EncodeToString(rnd[:])))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	man := snapManifest{Created: time.Now().UTC().Format(time.RFC3339), Tool: tool}
	for i, rel := range uniq {
		full, err := ws.Resolve(rel)
		if err != nil {
			continue
		}
		fi, err := os.Stat(full)
		if err != nil {
			man.Files = append(man.Files, snapFile{Rel: rel})
			continue
		}
		if fi.IsDir() {
			man.Files = append(man.Files, snapFile{Rel: rel, Existed: true, IsDir: true})
			continue
		}
		data, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		backup := fmt.Sprintf("f%d", i)
		if err := os.WriteFile(filepath.Join(dir, backup), data, 0o600); err != nil {
			continue
		}
		man.Files = append(man.Files, snapFile{Rel: rel, Existed: true, Backup: backup})
	}
	body, err := json.MarshalIndent(man, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), append(body, '\n'), 0o600); err != nil {
		return err
	}
	pruneSnapshots(root)
	if clearRedo {
		if base, ok := snapshotWorkspaceDir(ws); ok {
			_ = os.RemoveAll(filepath.Join(base, "redo"))
		}
	}
	return nil
}

// snapshotDirs lists snapshot directory names newest first. Names start
// with the capture time in milliseconds, so lexical order is time order.
func snapshotDirs(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	return names
}

func pruneSnapshots(root string) {
	dirs := snapshotDirs(root)
	if len(dirs) <= maxSnapshots {
		return
	}
	for _, d := range dirs[maxSnapshots:] {
		_ = os.RemoveAll(filepath.Join(root, d))
	}
}

// SnapshotCount reports how many snapshots this workspace has stored.
func SnapshotCount(ws *Workspace) int {
	root, ok := snapshotWorkspaceDir(ws)
	if !ok {
		return 0
	}
	return len(snapshotDirs(filepath.Join(root, "undo")))
}

// RestoreLatestSnapshot is /undo: pop the newest undo snapshot, capture
// the current state onto the redo stack, then put the snapshot's files
// back. A second /undo steps one further back; /redo walks forward again.
func RestoreLatestSnapshot(ws *Workspace) (string, bool, error) {
	return restoreFromSnapshot(ws, "undo", "redo")
}

// RedoLatestSnapshot is /redo: the mirror image of RestoreLatestSnapshot.
func RedoLatestSnapshot(ws *Workspace) (string, bool, error) {
	return restoreFromSnapshot(ws, "redo", "undo")
}

func restoreFromSnapshot(ws *Workspace, fromStack, toStack string) (string, bool, error) {
	root, ok := snapshotWorkspaceDir(ws)
	if !ok {
		return "", false, fmt.Errorf("no profile directory")
	}
	stack := filepath.Join(root, fromStack)
	dirs := snapshotDirs(stack)
	if len(dirs) == 0 {
		return "", false, nil
	}
	dir := filepath.Join(stack, dirs[0])
	body, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", false, fmt.Errorf("discarding unreadable snapshot: %w", err)
	}
	var man snapManifest
	if err := json.Unmarshal(body, &man); err != nil {
		_ = os.RemoveAll(dir)
		return "", false, fmt.Errorf("discarding corrupt snapshot: %w", err)
	}
	// Load every payload into memory BEFORE popping the directory: the
	// restore below writes from these bytes, never from disk again.
	payloads := map[string][]byte{}
	for _, f := range man.Files {
		if f.Backup != "" {
			if data, err := os.ReadFile(filepath.Join(dir, f.Backup)); err == nil {
				payloads[f.Rel] = data
			}
		}
	}
	_ = os.RemoveAll(dir)
	rels := make([]string, 0, len(man.Files))
	for _, f := range man.Files {
		rels = append(rels, f.Rel)
	}
	_ = captureSnapshot(ws, "/"+fromStack, rels, toStack, false)
	for _, f := range man.Files {
		full, err := ws.Resolve(f.Rel)
		if err != nil {
			continue
		}
		switch {
		case f.IsDir:
			_ = os.MkdirAll(full, 0o755)
		case !f.Existed:
			_ = os.Remove(full)
		default:
			data, ok := payloads[f.Rel]
			if !ok {
				continue
			}
			_ = os.MkdirAll(filepath.Dir(full), 0o755)
			_ = os.WriteFile(full, data, 0o644)
		}
	}
	return fmt.Sprintf("restored %d path(s) from before %q (%s)", len(man.Files), man.Tool, man.Created), true, nil
}

// mutatingToolPaths lists the workspace paths a call is about to change,
// for snapshotting. Shell/git calls are deliberately absent: their effects
// cannot be captured path by path.
func mutatingToolPaths(call ToolCall) []string {
	switch call.Name {
	case "write_file", "edit_file":
		if p := call.Arg("path"); p != "" {
			return []string{p}
		}
	case "multi_edit":
		var out []string
		for _, e := range call.Objects("edits") {
			if p := strings.TrimSpace(objectString(e, "path")); p != "" {
				out = append(out, p)
			}
		}
		return out
	case "mass_delete":
		return call.Strings("paths")
	case "patch":
		return patchPaths(call.Arg("patch"))
	case "format_file":
		if p := call.Arg("path"); p != "" {
			return []string{p}
		}
	}
	return nil
}

// patchPaths extracts the touched workspace paths from a unified diff's
// file headers, for snapshotting. /dev/null sides contribute nothing.
func patchPaths(diff string) []string {
	seen := map[string]bool{}
	var out []string
	for _, line := range strings.Split(diff, "\n") {
		if !strings.HasPrefix(line, "--- ") && !strings.HasPrefix(line, "+++ ") {
			continue
		}
		p := strings.TrimSpace(line[4:])
		if tab := strings.IndexByte(p, '\t'); tab >= 0 {
			p = strings.TrimSpace(p[:tab])
		}
		if p == "/dev/null" {
			continue
		}
		p = strings.TrimPrefix(p, "a/")
		p = strings.TrimPrefix(p, "b/")
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}
