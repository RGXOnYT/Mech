package mech

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// MAX_HISTORY_TURNS caps how much prior conversation is replayed as context.
const MAX_HISTORY_TURNS = 12

// NewID mints a unique identifier.
func NewID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand does not fail in practice; keep ids unique anyway.
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// HasDraft reports whether closing this tab would lose typed text.
func (s *Session) HasDraft() bool { return strings.TrimSpace(s.Draft) != "" }

// PushEntry appends a transcript row, stamping its time and id.
func (s *Session) PushEntry(e TranscriptEntry) {
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now()
	}
	if e.ID == "" {
		e.ID = NewID()
	}
	s.Transcript = append(s.Transcript, e)
}

// NewSessionManager returns a manager with one welcome tab.
func NewSessionManager(workspace string) *SessionManager {
	m := &SessionManager{}
	m.Create("Welcome", workspace)
	s := m.ActiveSession()
	s.PushEntry(TranscriptEntry{
		Kind: EntrySystem,
		Text: "Welcome to Mech. Connect a provider, pick a skill, and describe the work. Every tool runs inside the sandbox and waits for approval unless the policy says otherwise.",
	})
	return m
}

// Session returns a tab by id, or nil.
func (m *SessionManager) Session(id string) *Session {
	for _, s := range m.Tabs {
		if s.ID == id {
			return s
		}
	}
	return nil
}

// ActiveSession returns the focused tab, or nil.
func (m *SessionManager) ActiveSession() *Session { return m.Session(m.Active) }

// Create adds a tab titled title and focuses it. Returns its id.
func (m *SessionManager) Create(title, workspace string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		title = fmt.Sprintf("Session %d", len(m.Tabs)+1)
	}
	s := &Session{ID: NewID(), Title: title, Workspace: workspace, Mode: ModeBuild, Skill: "build"}
	m.Tabs = append(m.Tabs, s)
	m.Active = s.ID
	return s.ID
}

// Close removes a tab. The last tab stays, as do tabs holding unsent draft
// text or a tool waiting on approval — the app shows the message and retries.
func (m *SessionManager) Close(id string) error {
	i := -1
	for n, s := range m.Tabs {
		if s.ID == id {
			i = n
			break
		}
	}
	if i < 0 {
		return fmt.Errorf("no session %q", id)
	}
	if len(m.Tabs) == 1 {
		return fmt.Errorf("cannot close the last session")
	}
	s := m.Tabs[i]
	if s.HasDraft() {
		return fmt.Errorf("%q has unsent draft text; discard it first", s.Title)
	}
	if len(s.Attachments) > 0 {
		return fmt.Errorf("%q has unsent attachments; discard them first", s.Title)
	}
	if len(s.PendingApprovals) > 0 {
		return fmt.Errorf("%q has %d pending approval(s); approve or deny first", s.Title, len(s.PendingApprovals))
	}

	m.Tabs = append(m.Tabs[:i], m.Tabs[i+1:]...)
	if m.Active == id {
		// Focus the neighbour that took this slot, else the one before it.
		j := i
		if j >= len(m.Tabs) {
			j = len(m.Tabs) - 1
		}
		m.Active = m.Tabs[j].ID
	}
	return nil
}

// NextTab focuses the tab after the active one, wrapping at the end.
func (m *SessionManager) NextTab() { m.cycle(1) }

// PrevTab focuses the tab before the active one, wrapping at the start.
func (m *SessionManager) PrevTab() { m.cycle(-1) }

func (m *SessionManager) cycle(step int) {
	n := len(m.Tabs)
	if n == 0 {
		return
	}
	i := 0
	for k, s := range m.Tabs {
		if s.ID == m.Active {
			i = k
			break
		}
	}
	m.Active = m.Tabs[((i+step)%n+n)%n].ID
}

// History returns prior user/assistant turns for a session, oldest first.
// Tool and system rows are operational detail, not conversation. A user
// message with no reply yet is kept with an empty assistant side so a
// retried run still carries its prompt.
func (m *SessionManager) History(id string) []Turn {
	s := m.Session(id)
	if s == nil {
		return nil
	}
	var turns []Turn
	var pending string
	var pendingImages []ChatImage
	havePending := false
	for _, e := range s.Transcript {
		text := strings.TrimSpace(e.Text)
		var images []ChatImage
		if e.Kind == EntryUser && len(e.Attachments) > 0 {
			// Re-attach what rode with that prompt: inlined text and image
			// bytes. Without this a follow-up "what is in the screenshot?"
			// would reach a model that never saw it.
			extra, imgs := attachmentHistory(e.Attachments)
			text += extra
			images = imgs
		}
		if text == "" && len(images) == 0 {
			continue
		}
		switch e.Kind {
		case EntryUser:
			if havePending {
				turns = append(turns, Turn{User: pending, Images: pendingImages})
			}
			pending, pendingImages = text, images
			havePending = true
		case EntryAssistant:
			if havePending {
				turns = append(turns, Turn{User: pending, Assistant: text, Images: pendingImages})
				pending, pendingImages = "", nil
				havePending = false
			}
		}
	}
	if havePending {
		turns = append(turns, Turn{User: pending, Images: pendingImages})
	}
	if len(turns) > MAX_HISTORY_TURNS {
		turns = turns[len(turns)-MAX_HISTORY_TURNS:]
	}
	return turns
}
