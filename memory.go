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

// LoadMemory returns the saved entries without the heading, or "" when
// there is no memory file yet. A hand-written file without the heading is
// returned as-is.
func LoadMemory() string {
	path, ok := memoryPath()
	if !ok {
		return ""
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	text := strings.TrimSpace(string(body))
	text = strings.TrimPrefix(text, memoryHeading)
	return strings.TrimSpace(text)
}

// AddMemory appends one entry. Saving the same line twice is a no-op, so a
// model that re-states a known fact does not bloat the file.
func AddMemory(text string) error {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return fmt.Errorf("empty memory entry")
	}
	if r := []rune(text); len(r) > maxMemoryEntryRunes {
		text = string(r[:maxMemoryEntryRunes])
	}
	path, ok := memoryPath()
	if !ok {
		return fmt.Errorf("no profile directory: %%LOCALAPPDATA%% is not set")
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
		return os.WriteFile(path, []byte(memoryHeading+"\n\n"+entry), 0o600)
	}
	if !strings.HasSuffix(existing, "\n") {
		existing += "\n"
	}
	return os.WriteFile(path, []byte(existing+entry), 0o600)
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
