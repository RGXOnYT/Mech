package mech

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Unified-diff patching, in the OpenCode shape: one call can rewrite
// several files, and every hunk is verified against the current content
// before anything is written — a patch that does not apply cleanly
// changes nothing at all.

type patchLine struct {
	kind byte // ' ', '-' or '+'
	text string
	noNL bool // "\ No newline at end of file" followed this line
}

type patchHunk struct {
	oldStart int
	lines    []patchLine
}

type patchFile struct {
	oldPath string // "" when /dev/null (creation)
	newPath string // "" when /dev/null (deletion)
	hunks   []patchHunk
}

// ApplyPatch applies a unified diff inside the workspace. File creations
// (--- /dev/null), deletions (+++ /dev/null) and renames (differing
// ---/+++ paths) are supported. Hunks must match exactly at their stated
// position, or at a unique position elsewhere in the file; an ambiguous
// or missing match fails the whole patch before any write.
func (w *Workspace) ApplyPatch(diff string) (string, error) {
	if len(diff) > 1<<20 {
		return "", fmt.Errorf("patch is too large (%d bytes)", len(diff))
	}
	files, err := parsePatch(diff)
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "", fmt.Errorf("no file patches found in the diff")
	}

	type plan struct {
		file    patchFile
		content string // serialized result; unused when del
		del     bool
		added   int
		removed int
	}
	var plans []plan
	for _, f := range files {
		p := plan{file: f, del: f.newPath == ""}
		lines, crlf, finalNL, err := w.readForPatch(f)
		if err != nil {
			return "", err
		}
		result, newFinalNL, err := applyHunks(f, lines, finalNL)
		if err != nil {
			return "", err
		}
		for _, h := range f.hunks {
			for _, l := range h.lines {
				switch l.kind {
				case '+':
					p.added++
				case '-':
					p.removed++
				}
			}
		}
		if p.del {
			if len(result) != 0 {
				return "", fmt.Errorf("patch for %s does not empty the file, so it cannot be deleted", f.oldPath)
			}
		} else {
			text := strings.Join(result, "\n")
			if len(result) > 0 && newFinalNL {
				text += "\n"
			}
			if crlf {
				text = strings.ReplaceAll(text, "\n", "\r\n")
			}
			p.content = text
		}
		plans = append(plans, p)
	}

	var out []string
	for _, p := range plans {
		verb := "patched"
		if p.del {
			verb = "deleted"
			if full, err := w.Resolve(p.file.oldPath); err == nil {
				if err := os.Remove(full); err != nil {
					return "", fmt.Errorf("delete %s: %w", p.file.oldPath, err)
				}
			}
		} else {
			if _, err := w.WriteFile(p.file.newPath, p.content); err != nil {
				return "", err
			}
			if p.file.oldPath != "" && p.file.oldPath != p.file.newPath {
				verb = "renamed to"
				if full, err := w.Resolve(p.file.oldPath); err == nil {
					_ = os.Remove(full)
				}
			}
		}
		out = append(out, fmt.Sprintf("%s %s (+%d -%d)", verb, p.file.newPath, p.added, p.removed))
	}
	return strings.Join(out, "\n"), nil
}

// readForPatch loads a patch target as LF-normalized lines plus the file's
// original newline style, so a patch preserves CRLF files byte-for-byte
// outside the lines it changes.
func (w *Workspace) readForPatch(f patchFile) (lines []string, crlf bool, finalNL bool, err error) {
	if f.oldPath == "" {
		return nil, false, true, nil
	}
	text, err := w.ReadRaw(f.oldPath)
	if err != nil {
		return nil, false, false, err
	}
	crlf = strings.Contains(text, "\r\n")
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	finalNL = strings.HasSuffix(norm, "\n")
	if norm == "" {
		return nil, crlf, true, nil
	}
	return strings.Split(strings.TrimSuffix(norm, "\n"), "\n"), crlf, finalNL, nil
}

func applyHunks(f patchFile, lines []string, finalNL bool) ([]string, bool, error) {
	result := append([]string(nil), lines...)
	outFinalNL := finalNL
	delta := 0
	for hi, h := range f.hunks {
		var oldBlock, newBlock []string
		for _, l := range h.lines {
			switch l.kind {
			case ' ':
				oldBlock = append(oldBlock, l.text)
				newBlock = append(newBlock, l.text)
			case '-':
				oldBlock = append(oldBlock, l.text)
			case '+':
				newBlock = append(newBlock, l.text)
			}
		}
		pos := -1
		if len(oldBlock) == 0 {
			pos = h.oldStart - 1 + delta
			if f.oldPath == "" {
				pos = 0
			}
			if pos < 0 || pos > len(result) {
				return nil, false, fmt.Errorf("patch for %s: hunk %d inserts outside the file", f.displayPath(), hi+1)
			}
		} else {
			preferred := h.oldStart - 1 + delta
			if preferred >= 0 && preferred+len(oldBlock) <= len(result) && equalLines(result[preferred:], oldBlock) {
				pos = preferred
			} else {
				matches := findBlock(result, oldBlock)
				switch len(matches) {
				case 0:
					return nil, false, fmt.Errorf("patch does not apply to %s: hunk %d (near line %d) not found", f.displayPath(), hi+1, h.oldStart)
				case 1:
					pos = matches[0]
				default:
					return nil, false, fmt.Errorf("patch is ambiguous for %s: hunk %d matches %d places", f.displayPath(), hi+1, len(matches))
				}
			}
		}
		atEOF := pos+len(oldBlock) == len(result)
		// Splice newBlock in place of oldBlock.
		next := make([]string, 0, len(result)-len(oldBlock)+len(newBlock))
		next = append(next, result[:pos]...)
		next = append(next, newBlock...)
		next = append(next, result[pos+len(oldBlock):]...)
		result = next
		delta += len(newBlock) - len(oldBlock)
		if atEOF {
			outFinalNL = finalNLFor(h, result, f.oldPath == "")
		}
	}
	return result, outFinalNL, nil
}

// finalNLFor resolves the trailing-newline flag after a hunk that touches
// the end of the file: a "\ No newline" marker on the last line of the
// new (or, failing that, old) block means the result has no final newline.
func finalNLFor(h patchHunk, result []string, creating bool) bool {
	lastNew, lastOld := byte(0), byte(0)
	var newNoNL, oldNoNL bool
	for _, l := range h.lines {
		switch l.kind {
		case '+':
			lastNew = '+'
			newNoNL = l.noNL
		case ' ':
			lastNew, lastOld = ' ', ' '
			newNoNL, oldNoNL = l.noNL, l.noNL
		case '-':
			lastOld = '-'
			oldNoNL = l.noNL
		}
	}
	_ = lastNew
	_ = lastOld
	if len(result) == 0 {
		return true
	}
	if newNoNL {
		return false
	}
	if oldNoNL && !creating {
		/* The old file ended without a newline and the patch did not add
		   one at the end: keep it that way. */
		return false
	}
	return true
}

func equalLines(lines, block []string) bool {
	if len(lines) < len(block) {
		return false
	}
	for i, l := range block {
		if lines[i] != l {
			return false
		}
	}
	return true
}

func findBlock(lines, block []string) []int {
	var out []int
	for i := 0; i+len(block) <= len(lines); i++ {
		if equalLines(lines[i:], block) {
			out = append(out, i)
		}
	}
	return out
}

func (f patchFile) displayPath() string {
	if f.newPath != "" {
		return f.newPath
	}
	return f.oldPath
}

func parsePatch(diff string) ([]patchFile, error) {
	diff = strings.ReplaceAll(diff, "\r\n", "\n")
	lines := strings.Split(diff, "\n")
	var files []patchFile
	i := 0
	for i < len(lines) {
		line := lines[i]
		if !strings.HasPrefix(line, "--- ") {
			i++
			continue
		}
		oldPath := patchHeaderPath(line)
		i++
		if i >= len(lines) || !strings.HasPrefix(lines[i], "+++ ") {
			return nil, fmt.Errorf("malformed patch: file header without +++ line")
		}
		newPath := patchHeaderPath(lines[i])
		i++
		f := patchFile{oldPath: oldPath, newPath: newPath}
		for i < len(lines) {
			l := lines[i]
			if strings.HasPrefix(l, "diff --git") || strings.HasPrefix(l, "--- ") {
				break
			}
			if !strings.HasPrefix(l, "@@ ") && l != "@@" {
				i++
				continue
			}
			hunk, n, err := parseHunk(lines[i:])
			if err != nil {
				return nil, err
			}
			f.hunks = append(f.hunks, hunk)
			i += n
		}
		if len(f.hunks) == 0 {
			return nil, fmt.Errorf("malformed patch: %s has no hunks", f.displayPath())
		}
		files = append(files, f)
	}
	return files, nil
}

func patchHeaderPath(line string) string {
	p := strings.TrimSpace(line[4:])
	if tab := strings.IndexByte(p, '\t'); tab >= 0 {
		p = strings.TrimSpace(p[:tab])
	}
	if p == "/dev/null" {
		return ""
	}
	p = strings.TrimPrefix(p, "a/")
	p = strings.TrimPrefix(p, "b/")
	return p
}

func parseHunk(lines []string) (patchHunk, int, error) {
	header := lines[0]
	fields := strings.Fields(strings.Trim(header, "@"))
	// fields: ["-old[,n]", "+new[,n]"] (trailing @@ context text may follow)
	if len(fields) < 2 {
		return patchHunk{}, 0, fmt.Errorf("malformed patch: bad hunk header %q", header)
	}
	oldStart, oldCount, err := parseRange(fields[0][1:])
	if err != nil {
		return patchHunk{}, 0, fmt.Errorf("malformed patch: bad hunk header %q", header)
	}
	_, newCount, err := parseRange(fields[1][1:])
	if err != nil {
		return patchHunk{}, 0, fmt.Errorf("malformed patch: bad hunk header %q", header)
	}
	h := patchHunk{oldStart: oldStart}
	consumed := 1
	oldSeen, newSeen := 0, 0
	for consumed < len(lines) {
		l := lines[consumed]
		if strings.HasPrefix(l, "@@ ") || strings.HasPrefix(l, "diff --git") || strings.HasPrefix(l, "--- ") {
			break
		}
		if len(l) > 0 && l[0] == '\\' {
			if len(h.lines) == 0 {
				return patchHunk{}, 0, fmt.Errorf("malformed patch: no-newline marker without a line")
			}
			h.lines[len(h.lines)-1].noNL = true
			consumed++
			continue
		}
		if oldSeen >= oldCount && newSeen >= newCount {
			break
		}
		var kind byte
		var text string
		switch {
		case l == "":
			kind, text = ' ', ""
		default:
			kind, text = l[0], l[1:]
		}
		switch kind {
		case ' ':
			oldSeen++
			newSeen++
		case '-':
			oldSeen++
		case '+':
			newSeen++
		default:
			return patchHunk{}, 0, fmt.Errorf("malformed patch: unexpected line %q in hunk", l)
		}
		h.lines = append(h.lines, patchLine{kind: kind, text: text})
		consumed++
	}
	if oldSeen != oldCount || newSeen != newCount {
		return patchHunk{}, 0, fmt.Errorf("malformed patch: hunk counts (%d/%d) do not match its header (%d/%d)", oldSeen, newSeen, oldCount, newCount)
	}
	return h, consumed, nil
}

func parseRange(s string) (start, count int, err error) {
	startStr, countStr, hasCount := strings.Cut(s, ",")
	start, err = strconv.Atoi(startStr)
	if err != nil {
		return 0, 0, err
	}
	count = 1
	if hasCount {
		count, err = strconv.Atoi(countStr)
		if err != nil {
			return 0, 0, err
		}
	}
	return start, count, nil
}
