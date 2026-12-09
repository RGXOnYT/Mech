package mech

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Attachments are operator files that ride with the next prompt. Images go to
// the provider as image blocks; text files are inlined so every protocol sees
// them the same way. A file is copied into the app's own store, so moving or
// deleting the original does not break a queued prompt.
const (
	// MaxAttachments bounds one prompt. Six is enough to show a few screens
	// and a code file without turning the composer into a file manager.
	MaxAttachments = 6
	// MaxImageBytes is the raw file size. Providers bill by the byte, and a
	// 10 MB picture is already far more detail than a model can use.
	MaxImageBytes = 10 << 20
	// MaxTextBytes keeps an attached log or source file from swallowing the
	// whole context window. Anything larger is a workspace file, not a prompt.
	MaxTextBytes = 256 << 10
	// MaxPendingBytes bounds the composer's attachments together.
	MaxPendingBytes = 24 << 20
	// MaxAttachRequest is the JSON body cap: base64 inflates by 4/3.
	MaxAttachRequest = 20 << 20
)

// Attachment is one file in the composer or one that rode with a past prompt.
type Attachment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	MIME string `json:"mime"`
	Kind string `json:"kind"` // image | text
	Size int    `json:"size"`
	// Path is where the app keeps its copy. It never leaves the backend; the
	// window only receives the metadata above.
	Path string `json:"path,omitempty"`
}

// ChatImage is image bytes in the shape a provider request needs.
type ChatImage struct {
	MIME string
	Data string // base64
}

// attachmentDir is next to sessions.json, so the store follows the same
// per-user data directory and the same test override.
func attachmentDir() string {
	return filepath.Join(filepath.Dir(sessionsPath()), "attachments")
}

// storeAttachment validates one uploaded file and writes the app's copy.
func storeAttachment(name, declared string, data []byte) (Attachment, error) {
	name = cleanAttachmentName(name)
	if len(data) == 0 {
		return Attachment{}, fmt.Errorf("%s is empty", name)
	}
	kind, mime, err := classifyAttachment(name, declared, data)
	if err != nil {
		return Attachment{}, err
	}
	dir := attachmentDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Attachment{}, err
	}
	id := NewID()
	path := filepath.Join(dir, id+attachmentExt(mime))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return Attachment{}, err
	}
	return Attachment{
		ID:   id,
		Name: name,
		MIME: mime,
		Kind: kind,
		Size: len(data),
		Path: path,
	}, nil
}

func cleanAttachmentName(name string) string {
	name = strings.TrimSpace(strings.ReplaceAll(name, "\\", "/"))
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "attachment"
	}
	if r := []rune(name); len(r) > 80 {
		name = string(r[:80])
	}
	return name
}

// classifyAttachment decides image vs text from the bytes, not the extension:
// a renamed binary is still not something a model can read as prose.
func classifyAttachment(name, declared string, data []byte) (kind, mime string, err error) {
	declared = strings.ToLower(strings.TrimSpace(declared))
	if i := strings.IndexByte(declared, ';'); i >= 0 {
		declared = strings.TrimSpace(declared[:i])
	}
	sniff := http.DetectContentType(data)
	if i := strings.IndexByte(sniff, ';'); i >= 0 {
		sniff = strings.TrimSpace(sniff[:i])
	}

	// SVG is an image to a browser but text to a model. Inline it.
	if declared == "image/svg+xml" || sniff == "image/svg+xml" ||
		strings.HasSuffix(strings.ToLower(name), ".svg") {
		if len(data) > MaxTextBytes {
			return "", "", fmt.Errorf("%s is too large to attach (max %s)", name, sizeLabel(MaxTextBytes))
		}
		return "text", "image/svg+xml", nil
	}

	candidate := declared
	if candidate == "" || candidate == "application/octet-stream" {
		candidate = sniff
	}
	switch candidate {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		if len(data) > MaxImageBytes {
			return "", "", fmt.Errorf("%s is too large to attach (max %s)", name, sizeLabel(MaxImageBytes))
		}
		return "image", candidate, nil
	}
	if strings.HasPrefix(candidate, "image/") {
		return "", "", fmt.Errorf("%s: %s images are not supported (use PNG, JPEG, GIF or WebP)", name, candidate)
	}

	if len(data) > MaxTextBytes {
		return "", "", fmt.Errorf("%s is too large to attach (max %s)", name, sizeLabel(MaxTextBytes))
	}
	if looksBinary(data) || !utf8.Valid(data) {
		return "", "", fmt.Errorf("%s is not an image or a text file", name)
	}
	if strings.HasPrefix(declared, "text/") {
		return "text", declared, nil
	}
	return "text", "text/plain", nil
}

// looksBinary rejects the common archives and documents a model cannot read
// as inlined text. UTF-8 and control-character checks catch the rest.
func looksBinary(data []byte) bool {
	head := data
	if len(head) > 8192 {
		head = head[:8192]
	}
	for _, sig := range [][]byte{
		[]byte("%PDF"), []byte("PK\x03\x04"), []byte("\x7fELF"), []byte("MZ"),
		[]byte("\xd0\xcf\x11\xe0"), []byte("Rar!\x1a\x07"), []byte("7z\xbc\xaf"),
	} {
		if bytes.HasPrefix(data, sig) {
			return true
		}
	}
	bad := 0
	for _, b := range head {
		if b == 0 {
			return true
		}
		if b < 0x09 || (b > 0x0d && b < 0x20) {
			bad++
		}
	}
	return len(head) > 0 && bad*10 > len(head)
}

func attachmentExt(mime string) string {
	switch mime {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	}
	return ".txt"
}

func sizeLabel(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// Attach copies one file into the active session's pending attachments.
func (a *App) Attach(name, declared string, data []byte) (Attachment, error) {
	s := a.mgr.ActiveSession()
	if s == nil {
		return Attachment{}, fmt.Errorf("no active session")
	}
	if len(s.Attachments) >= MaxAttachments {
		return Attachment{}, fmt.Errorf("this prompt already has %d attachments", MaxAttachments)
	}
	total := 0
	for _, att := range s.Attachments {
		total += att.Size
	}
	if total+len(data) > MaxPendingBytes {
		return Attachment{}, fmt.Errorf("attachments would exceed %s", sizeLabel(MaxPendingBytes))
	}
	att, err := storeAttachment(name, declared, data)
	if err != nil {
		return Attachment{}, err
	}
	s.Attachments = append(s.Attachments, att)
	a.status = "Attached " + att.Name
	return att, nil
}

// Detach removes a pending attachment. Its file is deleted only when no
// transcript row still refers to it, so a sent picture keeps working after a
// resume.
func (a *App) Detach(id string) {
	s := a.mgr.ActiveSession()
	if s == nil {
		return
	}
	for i, att := range s.Attachments {
		if att.ID != id {
			continue
		}
		s.Attachments = append(s.Attachments[:i], s.Attachments[i+1:]...)
		if !a.attachmentInUse(att.ID) {
			_ = os.Remove(att.Path)
		}
		a.status = "Removed " + att.Name
		return
	}
}

func (a *App) attachmentInUse(id string) bool {
	for _, s := range a.mgr.Tabs {
		for _, att := range s.Attachments {
			if att.ID == id {
				return true
			}
		}
		for _, e := range s.Transcript {
			for _, att := range e.Attachments {
				if att.ID == id {
					return true
				}
			}
		}
	}
	return false
}

// discardAttachments deletes pending files from a tab that is being thrown
// away, unless the same file is referenced somewhere else.
func (a *App) discardAttachments(s *Session) {
	if s == nil {
		return
	}
	atts := s.Attachments
	s.Attachments = nil
	for _, att := range atts {
		if !a.attachmentInUse(att.ID) {
			_ = os.Remove(att.Path)
		}
	}
}

// attachmentPayload reads the pending files and splits them into the text
// block the prompt needs and the images the provider needs. It runs before the
// draft is cleared: a missing file must leave the composer intact.
func attachmentPayload(atts []Attachment) (string, []ChatImage, error) {
	var b strings.Builder
	var images []ChatImage
	for _, att := range atts {
		if att.Path == "" {
			continue
		}
		data, err := os.ReadFile(att.Path)
		if err != nil {
			return "", nil, fmt.Errorf("attachment %q: %w", att.Name, err)
		}
		appendAttachment(&b, &images, att, data)
	}
	return b.String(), images, nil
}

// attachmentHistory is the lenient form used when replaying an older turn: a
// file the operator later deleted must not stop the conversation, so it is
// skipped and the typed words still go through.
func attachmentHistory(atts []Attachment) (string, []ChatImage) {
	var b strings.Builder
	var images []ChatImage
	for _, att := range atts {
		if att.Path == "" {
			continue
		}
		data, err := os.ReadFile(att.Path)
		if err != nil {
			continue
		}
		appendAttachment(&b, &images, att, data)
	}
	return b.String(), images
}

// appendAttachment adds one file to the text block or the image list.
func appendAttachment(b *strings.Builder, images *[]ChatImage, att Attachment, data []byte) {
	switch att.Kind {
	case "image":
		mime := att.MIME
		if mime == "" {
			mime = "image/png"
		}
		*images = append(*images, ChatImage{MIME: mime, Data: base64.StdEncoding.EncodeToString(data)})
	case "text":
		b.WriteString("\n\n--- attached file: " + att.Name + " ---\n")
		b.Write(data)
		if len(data) == 0 || data[len(data)-1] != '\n' {
			b.WriteByte('\n')
		}
		b.WriteString("--- end of " + att.Name + " ---")
	}
}

func snapAttachments(list []Attachment) []SnapAttachment {
	if len(list) == 0 {
		return nil
	}
	out := make([]SnapAttachment, 0, len(list))
	for _, att := range list {
		out = append(out, SnapAttachment{
			ID:   att.ID,
			Name: att.Name,
			MIME: att.MIME,
			Kind: att.Kind,
			Size: att.Size,
		})
	}
	return out
}
