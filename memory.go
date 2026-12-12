package mech

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Long-term memory, in the Hermes/OpenCode shape: one plain markdown file
// in the profile directory (%LOCALAPPDATA%\mech\memory.md) that survives
// every session and is injected into each prompt. The operator edits it by
// hand or with /memory; the model saves to it with the remember tool
// (behind the same approval gate as every other tool).

const memoryHeading = "# Mech memory"

// maxMemoryEntryRunes keeps one entry to one line's worth of sense.
const maxMemoryEntryRunes = 1000

// profileDir is %LOCALAPPDATA%\mech — the same home settings.json lives in.
func profileDir() (string, bool) {
	base := localAppDataOverride
	if base == "" {
		v := os.Getenv("LOCALAPPDATA")
		if v == "" {
			return "", false
		}
		base = v
	}
	return filepath.Join(base, "mech"), true
}

func memoryPath() (string, bool) {
	dir, ok := profileDir()
	if !ok {
		return "", false
	}
	return filepath.Join(dir, "memory.md"), true
}

const userHeading = "# User profile"

// userPath is the USER.md twin of memory.md (Hermes keeps both: what the
// agent should know about the world, and who the operator is).
func userPath() (string, bool) {
	dir, ok := profileDir()
	if !ok {
		return "", false
	}
	return filepath.Join(dir, "user.md"), true
}

func readMemoryFile(path string) string {
	body, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	text := strings.TrimSpace(string(body))
	text = strings.TrimPrefix(text, memoryHeading)
	text = strings.TrimPrefix(text, userHeading)
	return strings.TrimSpace(text)
}

// LoadMemory returns the saved entries without the heading, or "" when
// there is no memory file yet. A hand-written file without the heading is
// returned as-is.
func LoadMemory() string {
	path, ok := memoryPath()
	if !ok {
		return ""
	}
	return readMemoryFile(path)
}

// LoadUserProfile returns the operator profile entries, or "".
func LoadUserProfile() string {
	path, ok := userPath()
	if !ok {
		return ""
	}
	return readMemoryFile(path)
}

// AddMemory appends one entry to memory.md. Saving the same line twice
// is a no-op, so a model that re-states a known fact does not bloat it.
func AddMemory(text string) error {
	path, ok := memoryPath()
	if !ok {
		return fmt.Errorf("no profile directory: %%LOCALAPPDATA%% is not set")
	}
	return appendMemoryEntry(path, memoryHeading, text)
}

func cleanMemoryText(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > maxMemoryEntryRunes {
		text = string(r[:maxMemoryEntryRunes])
	}
	return text
}

func appendMemoryEntry(path, heading, text string) error {
	text = cleanMemoryText(text)
	if text == "" {
		return fmt.Errorf("empty memory entry")
	}
	var existing string
	if body, err := os.ReadFile(path); err == nil {
		existing = string(body)
	}
	entry := "- " + text + "\n"
	if strings.Contains(existing, entry) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if existing == "" {
		return os.WriteFile(path, []byte(heading+"\n\n"+entry), 0o600)
	}
	if !strings.HasSuffix(existing, "\n") {
		existing += "\n"
	}
	return os.WriteFile(path, []byte(existing+entry), 0o600)
}

// MemoryAction is the memory tool's verb surface (Hermes-style): add,
// replace and remove single entries in memory.md or user.md, or read the
// whole file. Replace/remove match on a unique line containing old_text.
func MemoryAction(target, action, text, oldText string) (string, error) {
	var path, heading string
	var ok bool
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "", "memory":
		path, ok = memoryPath()
		heading = memoryHeading
	case "user", "profile":
		path, ok = userPath()
		heading = userHeading
	default:
		return "", fmt.Errorf("unknown memory target %q (memory or user)", target)
	}
	if !ok {
		return "", fmt.Errorf("no profile directory: %%LOCALAPPDATA%% is not set")
	}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "", "read", "list":
		content := readMemoryFile(path)
		if content == "" {
			return "(empty)", nil
		}
		return content, nil
	case "add":
		text = cleanMemoryText(text)
		if text == "" {
			return "", fmt.Errorf("nothing to save: text is empty")
		}
		if err := appendMemoryEntry(path, heading, text); err != nil {
			return "", err
		}
		return "saved to " + filepath.Base(path) + ": " + text, nil
	case "replace", "remove":
		oldText = strings.TrimSpace(oldText)
		if oldText == "" {
			return "", fmt.Errorf("%s needs old_text identifying the entry", action)
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("nothing saved yet")
		}
		lines := strings.Split(string(body), "\n")
		var hit = -1
		for i, l := range lines {
			if strings.Contains(l, oldText) {
				if hit >= 0 {
					return "", fmt.Errorf("old_text matches more than one entry; be more specific")
				}
				hit = i
			}
		}
		if hit < 0 {
			return "", fmt.Errorf("no entry matches %q", oldText)
		}
		if action == "remove" {
			lines = append(lines[:hit], lines[hit+1:]...)
		} else {
			text = cleanMemoryText(text)
			if text == "" {
				return "", fmt.Errorf("replace needs the new text")
			}
			lines[hit] = "- " + text
		}
		out := strings.Join(lines, "\n")
		if err := os.WriteFile(path, []byte(out), 0o600); err != nil {
			return "", err
		}
		if action == "remove" {
			return "removed: " + oldText, nil
		}
		return "replaced with: " + text, nil
	default:
		return "", fmt.Errorf("unknown memory action %q (add, replace, remove, read)", action)
	}
}

// ClearMemory forgets everything. A missing file is already clear.
func ClearMemory() error {
	path, ok := memoryPath()
	if !ok {
		return fmt.Errorf("no profile directory: %%LOCALAPPDATA%% is not set")
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// truncateRunes caps s at max runes with a visible marker, for the copies
// of rules/memory that ride along in every prompt.
func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "\n[truncated]"
}
