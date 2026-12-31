package mech

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The sessions are saved so a conversation can be picked up again after a
// restart. /resume lists what was left behind and opens one.

// MaxSavedSessions is how many sessions are kept on disk.
const MaxSavedSessions = 30

// savedSession is one session as it was left.
type savedSession struct {
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	Goal        string            `json:"goal"`
	Mode        Mode              `json:"mode"`
	Skill       string            `json:"skill,omitempty"`
	Workspace   string            `json:"workspace"`
	Style       string            `json:"style,omitempty"`
	Rules       string            `json:"rules,omitempty"`
	Autonomy    string            `json:"autonomy,omitempty"`
	Budget      int               `json:"budget,omitempty"`
	Draft       string            `json:"draft,omitempty"`
	Attachments []Attachment      `json:"attachments,omitempty"`
	Transcript  []TranscriptEntry `json:"transcript"`
	Updated     time.Time         `json:"updated"`
}

// sessionsPath is where the saved sessions live.
func sessionsPath() string {
	dir := os.Getenv("LOCALAPPDATA")
	if dir == "" {
		dir = "."
	}
	return filepath.Join(dir, "mech", "sessions.json")
}

// SaveSessions writes the sessions that have something worth keeping. A tab
// with only a draft is worth keeping: the close guard already promises that
// typed text is not lost, and quitting is just another close.
func SaveSessions(mgr *SessionManager) error {
	var out []savedSession
	for _, s := range mgr.Tabs {
		if len(s.Transcript) == 0 && !s.HasDraft() && len(s.Attachments) == 0 {
			continue
		}
		out = append(out, savedSession{
			ID:          s.ID,
			Title:       s.Title,
			Goal:        s.Goal,
			Mode:        s.Mode,
			Skill:       s.Skill,
			Workspace:   s.Workspace,
			Style:       s.Style,
			Rules:       s.Rules,
			Autonomy:    s.Autonomy,
			Budget:      s.Budget,
			Draft:       s.Draft,
			Attachments: s.Attachments,
			Transcript:  s.Transcript,
			Updated:     time.Now(),
		})
	}
	if len(out) == 0 {
		_ = SaveWorkbench(mgr)
		return nil
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
	if len(out) > MaxSavedSessions {
		out = out[:MaxSavedSessions]
	}
	body, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	path := sessionsPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		return err
	}
	// The workbench is what was open, which may be a subset of the saved
	// conversations once older ones are kept around. Saving it here keeps the
	// two files in step after every run.
	_ = SaveWorkbench(mgr)
	return nil
}

// LoadSessions reads the saved sessions.
func LoadSessions() []savedSession {
	body, err := os.ReadFile(sessionsPath())
	if err != nil {
		return nil
	}
	var out []savedSession
	if json.Unmarshal(body, &out) != nil {
		return nil
	}
	return out
}

// SavedSessionInfo is one row in the window's session switcher: enough to
// recognise a conversation without loading its transcript.
type SavedSessionInfo struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Updated time.Time `json:"updated"`
	Count   int       `json:"count"`
	Draft   bool      `json:"draft"`
	// Preview is the first user message (or the goal), trimmed, so the
	// switcher can show what a saved conversation was about.
	Preview string `json:"preview,omitempty"`
}

// SavedSessionList summarises the saved conversations in /resume order. The
// index in this list (counting from 1) is what App.Resume expects.
func SavedSessionList() []SavedSessionInfo {
	saved := LoadSessions()
	if len(saved) == 0 {
		return nil
	}
	out := make([]SavedSessionInfo, 0, len(saved))
	for _, s := range saved {
		out = append(out, SavedSessionInfo{
			ID:      s.ID,
			Title:   s.Title,
			Updated: s.Updated,
			Count:   len(s.Transcript),
			Draft:   strings.TrimSpace(s.Draft) != "",
			Preview: savedPreview(s),
		})
	}
	return out
}

// savedPreview picks a short one-line glimpse of a saved conversation.
func savedPreview(s savedSession) string {
	text := ""
	for _, e := range s.Transcript {
		if e.Kind == EntryUser && strings.TrimSpace(e.Text) != "" {
			text = e.Text
			break
		}
	}
	if text == "" {
		text = s.Goal
	}
	text = strings.Join(strings.Fields(text), " ")
	rs := []rune(text)
	if len(rs) > 110 {
		text = string(rs[:110]) + "…"
	}
	return text
}

// Resume opens a saved session as a new tab, with its transcript restored.
//
// The number is the position in the list /resume shows, counting from 1.
func (a *App) Resume(number int) []Command {
	saved := LoadSessions()
	if len(saved) == 0 {
		a.status = "No saved conversations yet"
		return nil
	}
	if number < 1 || number > len(saved) {
		a.status = "Pick a number between 1 and " + itoa(len(saved))
		return nil
	}
	return a.resumeSaved(saved[number-1])
}

// ResumeSaved opens a saved session by its stable id. The window's switcher
// uses this instead of a list position: saving another conversation between
// opening the switcher and clicking a row must not resume its neighbour.
func (a *App) ResumeSaved(id string) []Command {
	for _, sv := range LoadSessions() {
		if sv.ID == id {
			return a.resumeSaved(sv)
		}
	}
	a.status = "That saved conversation is gone"
	return nil
}

// workbenchTab is the state of one open tab. It deliberately excludes the
// transcript (those live in sessions.json and can be large); keeping the tab's
// own identity here means even a fresh, renamed or draft-only tab survives a
// restart, instead of vanishing because SaveSessions had nothing to persist.
type workbenchTab struct {
	ID          string       `json:"id"`
	Title       string       `json:"title"`
	Goal        string       `json:"goal,omitempty"`
	Mode        Mode         `json:"mode"`
	Skill       string       `json:"skill,omitempty"`
	Workspace   string       `json:"workspace"`
	Style       string       `json:"style,omitempty"`
	Rules       string       `json:"rules,omitempty"`
	Autonomy    string       `json:"autonomy,omitempty"`
	Budget      int          `json:"budget,omitempty"`
	Draft       string       `json:"draft,omitempty"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

// workbenchState is what was open, in tab order. Open stays for older files.
type workbenchState struct {
	Open   []string       `json:"open,omitempty"`
	Tabs   []workbenchTab `json:"tabs"`
	Active string         `json:"active"`
}

// workbenchPath is next to sessions.json.
func workbenchPath() string {
	dir := os.Getenv("LOCALAPPDATA")
	if dir == "" {
		dir = "."
	}
	return filepath.Join(dir, "mech", "workbench.json")
}

// SaveWorkbench records the open tabs and which one had focus. It is cheap,
// and is called after every tab change and run, so a crash reopens the same
// window instead of an empty one.
func SaveWorkbench(mgr *SessionManager) error {
	if mgr == nil {
		return nil
	}
	state := workbenchState{
		Open:   make([]string, 0, len(mgr.Tabs)),
		Tabs:   make([]workbenchTab, 0, len(mgr.Tabs)),
		Active: mgr.Active,
	}
	for _, s := range mgr.Tabs {
		if s == nil || s.ID == "" {
			continue
		}
		state.Open = append(state.Open, s.ID)
		state.Tabs = append(state.Tabs, workbenchTab{
			ID:          s.ID,
			Title:       s.Title,
			Goal:        s.Goal,
			Mode:        s.Mode,
			Skill:       s.Skill,
			Workspace:   s.Workspace,
			Style:       s.Style,
			Rules:       s.Rules,
			Autonomy:    s.Autonomy,
			Budget:      s.Budget,
			Draft:       s.Draft,
			Attachments: s.Attachments,
		})
	}
	body, err := json.Marshal(state)
	if err != nil {
		return err
	}
	path := workbenchPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, body, 0o600)
}

func loadWorkbench() workbenchState {
	body, err := os.ReadFile(workbenchPath())
	if err != nil {
		return workbenchState{}
	}
	var out workbenchState
	if json.Unmarshal(body, &out) != nil {
		return workbenchState{}
	}
	return out
}

// RestoreWorkbench replaces the fresh Welcome tab with the tabs that were open
// when the app last saved. It returns how many tabs came back.
func (a *App) RestoreWorkbench() int {
	wb := loadWorkbench()
	if len(wb.Tabs) == 0 && len(wb.Open) == 0 {
		return 0
	}
	byID := make(map[string]savedSession)
	for _, sv := range LoadSessions() {
		byID[sv.ID] = sv
	}
	var tabs []*Session
	if len(wb.Tabs) > 0 {
		for _, wt := range wb.Tabs {
			sv, ok := byID[wt.ID]
			if !ok {
				sv = savedSession{ID: wt.ID}
			}
			// The workbench is the open tab's live state; sessions.json only
			// contributes the transcript that was saved alongside it.
			sv.Title = wt.Title
			sv.Goal = wt.Goal
			sv.Mode = wt.Mode
			sv.Skill = wt.Skill
			sv.Workspace = wt.Workspace
			sv.Style = wt.Style
			sv.Rules = wt.Rules
			sv.Autonomy = wt.Autonomy
			sv.Budget = wt.Budget
			sv.Draft = wt.Draft
			sv.Attachments = wt.Attachments
			tabs = append(tabs, sessionFromSaved(sv))
		}
	} else {
		// Legacy workbench: only IDs, so only sessions that also exist in
		// sessions.json can be rebuilt.
		for _, id := range wb.Open {
			if sv, ok := byID[id]; ok {
				tabs = append(tabs, sessionFromSaved(sv))
			}
		}
	}
	if len(tabs) == 0 {
		return 0
	}
	a.mgr.Tabs = tabs
	a.mgr.Active = wb.Active
	if a.mgr.Session(wb.Active) == nil {
		a.mgr.Active = tabs[0].ID
	}
	a.afterTabSwitch()
	a.status = "Reopened " + itoa(len(tabs)) + " session(s)"
	return len(tabs)
}

// sessionFromSaved rebuilds a tab without inventing a new id: the id is what
// ties the open tab to its saved row on the next save.
func sessionFromSaved(sv savedSession) *Session {
	skill := sv.Skill
	if skill == "" {
		skill = skillIDForMode(sv.Mode)
	}
	return &Session{
		ID:          sv.ID,
		Title:       sv.Title,
		Workspace:   sv.Workspace,
		Goal:        sv.Goal,
		Mode:        sv.Mode,
		Skill:       skill,
		Style:       sv.Style,
		Rules:       sv.Rules,
		Autonomy:    sv.Autonomy,
		Budget:      sv.Budget,
		Draft:       sv.Draft,
		Attachments: append([]Attachment(nil), sv.Attachments...),
		Transcript:  append([]TranscriptEntry(nil), sv.Transcript...),
	}
}

// resumeSaved is the shared restore path for both entry points.
func (a *App) resumeSaved(sv savedSession) []Command {
	if existing := a.mgr.Session(sv.ID); existing != nil {
		a.mgr.Active = sv.ID
		a.afterTabSwitch()
		a.status = "Focused: " + existing.Title
		return nil
	}
	s := sessionFromSaved(sv)
	a.mgr.Tabs = append(a.mgr.Tabs, s)
	a.mgr.Active = s.ID
	a.afterTabSwitch()
	a.status = "Resumed: " + s.Title
	return nil
}

// SavedSessionLines lists the saved conversations for /resume.
func SavedSessionLines() []string {
	saved := LoadSessions()
	if len(saved) == 0 {
		return nil
	}
	var out []string
	for i, s := range saved {
		when := s.Updated.Format("2006-01-02 15:04")
		out = append(out, strings.TrimSpace(itoa(i+1)+". "+s.Title+" — "+when+
			" ("+itoa(len(s.Transcript))+" messages)"))
	}
	return out
}

// DeleteSavedSession removes one saved conversation from disk by its stable
// id. Open tabs are unaffected: closing a tab is what removes it from the
// workbench, while this is the switcher's "forget this saved copy".
func DeleteSavedSession(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("no saved conversation id")
	}
	saved := LoadSessions()
	out := make([]savedSession, 0, len(saved))
	found := false
	for _, s := range saved {
		if s.ID == id {
			found = true
			continue
		}
		out = append(out, s)
	}
	if !found {
		return fmt.Errorf("that saved conversation is gone")
	}
	body, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	path := sessionsPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, body, 0o600)
}

// SearchSavedSessions is the session_search tool's engine (Hermes-style):
// case-insensitive substring search across every saved conversation's
// title, goal and transcript, newest first, with a windowed snippet per
// hit. limit defaults to 20 and clamps to 50.
func SearchSavedSessions(query string, limit int) string {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return ""
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	var lines []string
	for _, s := range LoadSessions() {
		if len(lines) >= limit {
			break
		}
		titleHit := strings.Contains(strings.ToLower(s.Title+" "+s.Goal), q)
		hits := 0
		for idx, e := range s.Transcript {
			if len(lines) >= limit {
				break
			}
			text := e.Text
			if text == "" {
				text = e.Summary
			}
			pos := strings.Index(strings.ToLower(text+" "+e.Summary+" "+e.Tool), q)
			if pos < 0 {
				continue
			}
			snippet := snippetAround(text, pos, 90)
			lines = append(lines, fmt.Sprintf("%s · %s · entry %d (%s): %s",
				s.Title, s.Updated.Format("2006-01-02 15:04"), idx+1, entryKind(e.Kind), snippet))
			hits++
		}
		if titleHit && hits == 0 && len(lines) < limit {
			lines = append(lines, fmt.Sprintf("%s · %s · (title/goal match)", s.Title, s.Updated.Format("2006-01-02 15:04")))
		}
	}
	if len(lines) == 0 {
		return "No saved conversations mention \"" + query + "\""
	}
	return strings.Join(lines, "\n")
}

// snippetAround returns up to width runes around byte offset pos of s
// (pos is into the lowercased haystack the caller searched, whose rune
// boundaries match s for the ASCII-dominant transcripts this serves),
// with ellipses where the window cuts.
func snippetAround(s string, pos, width int) string {
	r := []rune(s)
	// Map the byte offset back to a rune index conservatively.
	ri := 0
	for i := range s {
		if i >= pos {
			break
		}
		ri++
	}
	half := width / 2
	start := ri - half
	if start < 0 {
		start = 0
	}
	end := start + width
	if end > len(r) {
		end = len(r)
	}
	out := string(r[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(r) {
		out += "…"
	}
	return strings.Join(strings.Fields(out), " ")
}

// itoa is strconv.Itoa without the import in every file.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [24]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
