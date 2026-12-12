package mech

import (
	"encoding/base64"
	"os"
	"strings"
	"testing"
)

// captureRuntime records the prompt and images the app hands to the runtime.
type captureRuntime struct {
	prompt string
	images []ChatImage
}

func (c *captureRuntime) StartRun(_, prompt string, _ Mode, _ []Turn, opts ...RunOption) (string, error) {
	c.prompt = prompt
	for _, opt := range opts {
		c.images = append(c.images, opt.Images...)
	}
	return "task", nil
}
func (c *captureRuntime) CancelRun(_, _ string) error { return nil }
func (c *captureRuntime) Approve(string) error        { return nil }
func (c *captureRuntime) Deny(string, string) error   { return nil }
func (c *captureRuntime) Answer(string, string) error { return nil }
func (c *captureRuntime) Usage(string) int            { return 0 }
func (c *captureRuntime) Subscribe() <-chan Event     { return make(chan Event) }
func (c *captureRuntime) Label() string               { return "capture" }
func (c *captureRuntime) Workspace() string           { return "" }
func (c *captureRuntime) Close()                      {}

func TestAttachStoresImagesAndText(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	a := NewApp(NewFakeRuntime(), nil, "proj")

	png := []byte("\x89PNG\r\n\x1a\noperator-picture")
	img, err := a.Attach("shot.png", "image/png", png)
	if err != nil {
		t.Fatal(err)
	}
	if img.Kind != "image" || img.MIME != "image/png" || img.Size != len(png) {
		t.Fatalf("image attachment = %+v", img)
	}
	if _, err := os.Stat(img.Path); err != nil {
		t.Errorf("image was not stored: %v", err)
	}

	text := []byte("line one\nline two\n")
	doc, err := a.Attach("notes.go", "text/plain", text)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Kind != "text" || doc.MIME != "text/plain" {
		t.Fatalf("text attachment = %+v", doc)
	}

	snap := a.Snapshot()
	if got := len(snap.Sessions[0].Attachments); got != 2 {
		t.Fatalf("snapshot attachments = %d, want 2", got)
	}
}

func TestAttachRejectsBinaries(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	a := NewApp(NewFakeRuntime(), nil, "proj")

	for _, tc := range []struct {
		name string
		mime string
		data []byte
	}{
		{"setup.exe", "application/octet-stream", []byte("MZ\x90\x00binary")},
		{"paper.pdf", "application/pdf", []byte("%PDF-1.7\x00binary")},
		{"bundle.zip", "application/zip", []byte("PK\x03\x04binary")},
		{"vector.svg", "image/svg+xml", []byte("<svg><rect/></svg>")},
	} {
		_, err := a.Attach(tc.name, tc.mime, tc.data)
		if tc.name == "vector.svg" {
			if err != nil {
				t.Errorf("svg should be accepted as text: %v", err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s was accepted; want a rejection", tc.name)
		}
	}
}

// The prompt keeps the typed words and the transcript keeps the chips, while
// the provider gets the file contents and the image bytes.
func TestSubmitCarriesAttachments(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	rt := &captureRuntime{}
	a := NewApp(rt, nil, "proj")
	a.SetDraft("read this")

	png := []byte("\x89PNG\r\n\x1a\noperator-picture")
	if _, err := a.Attach("shot.png", "image/png", png); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Attach("notes.txt", "text/plain", []byte("hello from the file")); err != nil {
		t.Fatal(err)
	}

	cmds := a.Submit()
	if len(cmds) != 1 || cmds[0].Kind != EffectStartRun {
		t.Fatalf("submit = %+v", cmds)
	}
	if !strings.Contains(cmds[0].Prompt, "hello from the file") {
		t.Errorf("prompt does not carry the text file: %q", cmds[0].Prompt)
	}
	if !strings.Contains(cmds[0].Prompt, "read this") {
		t.Errorf("prompt lost the operator's words: %q", cmds[0].Prompt)
	}
	if len(cmds[0].Images) != 1 {
		t.Fatalf("images = %d, want 1", len(cmds[0].Images))
	}
	if cmds[0].Images[0].MIME != "image/png" {
		t.Errorf("image mime = %q", cmds[0].Images[0].MIME)
	}
	if cmds[0].Images[0].Data != base64.StdEncoding.EncodeToString(png) {
		t.Error("image bytes did not survive base64 encoding")
	}

	s := a.Manager().ActiveSession()
	if s.Draft != "" || len(s.Attachments) != 0 {
		t.Errorf("composer not cleared: draft=%q attachments=%d", s.Draft, len(s.Attachments))
	}
	last := s.Transcript[len(s.Transcript)-1]
	if last.Kind != EntryUser || last.Text != "read this" || len(last.Attachments) != 2 {
		t.Errorf("user row = %+v", last)
	}
}

func TestSubmitAttachmentOnlyUsesADefaultPrompt(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	a := NewApp(NewFakeRuntime(), nil, "proj")
	if _, err := a.Attach("notes.txt", "text/plain", []byte("contents")); err != nil {
		t.Fatal(err)
	}
	cmds := a.Submit()
	if len(cmds) != 1 {
		t.Fatalf("submit = %+v", cmds)
	}
	if !strings.Contains(cmds[0].Prompt, "Please look at the attached file(s).") {
		t.Errorf("default prompt missing: %q", cmds[0].Prompt)
	}
	if !strings.Contains(cmds[0].Prompt, "contents") {
		t.Errorf("file contents missing: %q", cmds[0].Prompt)
	}
}

func TestAttachmentsSurviveSaveAndResume(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	a := NewApp(NewFakeRuntime(), nil, "proj")
	att, err := a.Attach("notes.txt", "text/plain", []byte("keep me"))
	if err != nil {
		t.Fatal(err)
	}
	s := a.Manager().ActiveSession()
	s.PushEntry(TranscriptEntry{Kind: EntryUser, Text: "sent", Attachments: []Attachment{att}})
	if err := SaveSessions(a.Manager()); err != nil {
		t.Fatal(err)
	}

	b := NewApp(NewFakeRuntime(), nil, "proj")
	list := SavedSessionList()
	if len(list) != 1 {
		t.Fatalf("saved list = %d", len(list))
	}
	b.ResumeSaved(list[0].ID)
	got := b.Manager().ActiveSession()
	if len(got.Transcript) == 0 {
		t.Fatal("resumed tab has no transcript")
	}
	last := got.Transcript[len(got.Transcript)-1]
	if len(last.Attachments) != 1 {
		t.Fatalf("transcript attachments = %+v", got.Transcript)
	}
	if _, err := os.Stat(last.Attachments[0].Path); err != nil {
		t.Errorf("attachment file did not survive: %v", err)
	}
}

func TestDetachRemovesTheStoredFile(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	a := NewApp(NewFakeRuntime(), nil, "proj")
	att, err := a.Attach("notes.txt", "text/plain", []byte("remove me"))
	if err != nil {
		t.Fatal(err)
	}
	a.Detach(att.ID)
	if len(a.Manager().ActiveSession().Attachments) != 0 {
		t.Fatal("attachment still pending after detach")
	}
	if _, err := os.Stat(att.Path); !os.IsNotExist(err) {
		t.Errorf("stored file still exists: %v", err)
	}
}

func TestAttachmentOnlySessionIsSaved(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	m := NewSessionManager("proj")
	m.Tabs[0].Transcript = nil
	m.Tabs[0].Attachments = []Attachment{{ID: "a", Name: "x.txt", Kind: "text", Size: 3}}
	if err := SaveSessions(m); err != nil {
		t.Fatal(err)
	}
	if got := len(SavedSessionList()); got != 1 {
		t.Fatalf("saved sessions = %d, want the attachment-only tab", got)
	}
}
