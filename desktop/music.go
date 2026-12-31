package main

// The music library: the operator's own tracks, served to the window, plus
// imports from a link.
//
// Everything the window can ask for is scoped to one folder:
// %LOCALAPPDATA%\mech\music. Names arriving from the window are reduced to
// their last path element, checked against an extension allowlist, and only
// then joined under that folder - a name like ..\..\secrets.mp3 never names a
// file. Imports are the other way in: a direct audio link is downloaded over
// HTTP, anything else (YouTube, TikTok, ...) goes through yt-dlp as separate
// argv entries, never as a shell string.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode"
)

const (
	// maxMusicBytes caps one track. A four-minute lossless FLAC is around
	// 30 MB; 200 MB is generous without letting a stray link fill the disk.
	maxMusicBytes = 200 << 20
	// musicImportTimeout bounds a whole import, including yt-dlp's download
	// and conversion.
	musicImportTimeout = 5 * time.Minute
)

// musicExts is the allowlist: extension -> the Content-Type served for it.
var musicExts = map[string]string{
	".mp3":  "audio/mpeg",
	".m4a":  "audio/mp4",
	".ogg":  "audio/ogg",
	".wav":  "audio/wav",
	".flac": "audio/flac",
}

// ytdlpMissing is the exact hint the window shows when a YouTube/TikTok link
// arrives without yt-dlp installed. The front end prints it verbatim.
const ytdlpMissing = "yt-dlp is required to import from YouTube/TikTok. Install it with: winget install yt-dlp (or pip install yt-dlp), then retry - direct audio links (.mp3 etc.) work without it."

// musicDir is the library folder. It is created on demand by the handlers
// that need it; a missing folder just means an empty library.
func musicDir() string {
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		return filepath.Join(base, "mech", "music")
	}
	if cache, err := os.UserCacheDir(); err == nil && cache != "" {
		return filepath.Join(cache, "mech", "music")
	}
	return filepath.Join(os.TempDir(), "mech-music")
}

// musicTrack is one row of the playlist.
type musicTrack struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// musicBase reduces any input to its last path element, whichever separator
// the caller used, so "is this one bare file name?" means the same thing on
// every OS.
func musicBase(name string) string {
	return path.Base(strings.ReplaceAll(strings.TrimSpace(name), `\`, "/"))
}

// reservedWindowsName reports whether name is a device name Windows refuses
// as a file ("CON", "NUL", "COM1", ...), with or without its extension.
func reservedWindowsName(name string) bool {
	base := strings.ToUpper(strings.TrimSuffix(name, path.Ext(name)))
	switch base {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) &&
		base[3] >= '1' && base[3] <= '9' {
		return true
	}
	return false
}

// sanitizeMusicName makes any string safe as one file name inside the music
// folder: no separators, no Windows-reserved characters or device names, no
// control characters, collapsed whitespace, no leading or trailing dots or
// spaces. It never returns an empty name.
func sanitizeMusicName(name string) string {
	name = musicBase(name)
	name = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case r < 32 || r == 127:
			return -1
		case strings.ContainsRune(`<>:"/\|?*`, r):
			return -1
		default:
			return r
		}
	}, name)
	name = strings.Join(strings.Fields(name), " ")
	name = strings.Trim(name, ". ")
	if name == "" {
		return "track"
	}
	if reservedWindowsName(name) {
		name = "_" + name
	}
	return name
}

// sanitizeMusicFile keeps (or supplies) an audio extension while cleaning the
// stem: "AC:DC <live>.mp3" becomes "AC DC live.mp3".
func sanitizeMusicFile(name string) string {
	base := musicBase(name)
	ext := strings.ToLower(path.Ext(base))
	if _, ok := musicExts[ext]; !ok {
		ext = ".mp3"
	}
	return sanitizeMusicName(strings.TrimSuffix(base, path.Ext(base))) + ext
}

// safeMusicName validates a name that arrived from the window. Only a bare
// file name with an allowlisted extension passes.
func safeMusicName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "", false
	}
	if strings.ContainsAny(name, `/\`) || name != filepath.Base(name) {
		return "", false
	}
	if _, ok := musicExts[strings.ToLower(path.Ext(name))]; !ok {
		return "", false
	}
	return name, true
}

// listMusicTracks returns the playable files in dir, sorted the way the
// playlist shows them: case-insensitive by name. A missing folder is an empty
// library, not an error - the built-in track still plays.
func listMusicTracks(dir string) ([]musicTrack, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []musicTrack{}, nil
		}
		return nil, err
	}
	tracks := make([]musicTrack, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if _, ok := musicExts[strings.ToLower(path.Ext(e.Name()))]; !ok {
			continue
		}
		info, err := e.Info()
		if err != nil {
			// Vanished between ReadDir and Info: skip it, don't fail the list.
			continue
		}
		tracks = append(tracks, musicTrack{Name: e.Name(), Size: info.Size()})
	}
	sort.Slice(tracks, func(i, j int) bool {
		a, b := strings.ToLower(tracks[i].Name), strings.ToLower(tracks[j].Name)
		if a == b {
			return tracks[i].Name < tracks[j].Name
		}
		return a < b
	})
	return tracks, nil
}

// classifyMusicURL decides what an import link is: http(s) only, and direct
// when its path ends in a known audio extension. Everything else is handed to
// yt-dlp (YouTube, TikTok, SoundCloud, ...).
func classifyMusicURL(raw string) (direct bool, u *url.URL, err error) {
	u, err = url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false, nil, errors.New("that is not a valid link")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false, nil, errors.New("only http(s) links can be imported")
	}
	if u.Host == "" {
		return false, nil, errors.New("that link has no host")
	}
	_, known := musicExts[strings.ToLower(path.Ext(u.Path))]
	return known, u, nil
}

// findYTDLP locates yt-dlp: PATH first, then the common Windows install
// spots. It returns "" when there is none.
func findYTDLP(lookPath func(string) (string, error), candidates []string) string {
	if lookPath != nil {
		if p, err := lookPath("yt-dlp"); err == nil && p != "" {
			return p
		}
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	return ""
}

// pythonScriptCandidates expands <base>\Python*\Scripts\yt-dlp.exe for every
// Python install under base, newest name first. pip puts its console scripts
// there whether or not that Scripts folder made it onto PATH, so a
// "pip install yt-dlp" must still be discoverable.
func pythonScriptCandidates(base string) []string {
	if base == "" {
		return nil
	}
	matches, _ := filepath.Glob(filepath.Join(base, "Python*", "Scripts", "yt-dlp.exe"))
	sort.Sort(sort.Reverse(sort.StringSlice(matches)))
	return matches
}

// ytdlpCandidates are the places a Windows install usually lands besides PATH.
func ytdlpCandidates() []string {
	var out []string
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		out = append(out, filepath.Join(base, "Programs", "yt-dlp", "yt-dlp.exe"))
		// pip install without --user puts the launcher beside the interpreter.
		out = append(out, pythonScriptCandidates(filepath.Join(base, "Programs", "Python"))...)
	}
	if base := os.Getenv("APPDATA"); base != "" {
		// pip install --user: Roaming\Python\<version>\Scripts (and the older
		// Roaming\Python3xx\Scripts layout).
		out = append(out, pythonScriptCandidates(filepath.Join(base, "Python"))...)
		out = append(out, pythonScriptCandidates(base)...)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		// pip install --user on macOS/Linux, for operators who bring the
		// binary from another machine.
		out = append(out, filepath.Join(home, ".local", "bin", "yt-dlp"))
	}
	if cwd, err := os.Getwd(); err == nil {
		out = append(out, filepath.Join(cwd, "yt-dlp.exe"))
	}
	return out
}

// jsRuntimeArgs turns on a JavaScript runtime for yt-dlp's YouTube challenge
// solver. Recent yt-dlp only enables deno by default; on the common machine
// with Node installed, YouTube extraction stays degraded (or fails) unless the
// runtime is named explicitly. The runtime comes from PATH, so no path is
// passed through.
func jsRuntimeArgs(lookPath func(string) (string, error)) []string {
	if lookPath == nil {
		return nil
	}
	for _, runtime := range []string{"deno", "node", "bun"} {
		if p, err := lookPath(runtime); err == nil && p != "" {
			return []string{"--js-runtimes", runtime}
		}
	}
	return nil
}

// ytdlpRun is the impure yt-dlp edge: run it and return its stdout. Tests
// substitute a fake so the pipeline runs without the binary.
type ytdlpRun func(ctx context.Context, exe string, args []string) (string, error)

// runYTDLPCommand runs yt-dlp for real and keeps its output apart: stdout
// carries the printed file path, stderr the progress and the error.
func runYTDLPCommand(ctx context.Context, exe string, args []string) (string, error) {
	cmd := exec.CommandContext(ctx, exe, args...)
	hideConsole(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("yt-dlp timed out after %s", musicImportTimeout)
		}
		msg := lastLines(stderr.String(), 3)
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("yt-dlp failed: %s", msg)
	}
	return stdout.String(), nil
}

// lastLines keeps the tail of a captured stream: yt-dlp's actual error is on
// the last line, after pages of progress - and progress lines overwrite
// themselves with \r, so those count as line breaks too.
func lastLines(s string, n int) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// lastNonEmptyLine returns the last non-blank line of s: --print writes the
// final file path there, after any other output.
func lastNonEmptyLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			return line
		}
	}
	return ""
}

// musicError is a failure with the HTTP status the window should see and a
// message meant for the operator, not for a log.
type musicError struct {
	status int
	msg    string
}

func (e *musicError) Error() string { return e.msg }

// musicErr builds a musicError.
func musicErr(status int, format string, args ...any) error {
	return &musicError{status: status, msg: fmt.Sprintf(format, args...)}
}

// musicLibrary is the folder plus the impure edges (HTTP, yt-dlp), kept as
// fields so tests can drive the pipeline without a network or the binary.
type musicLibrary struct {
	dir        string
	client     *http.Client
	maxBytes   int64
	lookPath   func(string) (string, error)
	runYTDLP   ytdlpRun
	candidates []string
}

// newMusicLibrary is the real thing: the operator's folder, a bounded HTTP
// client and the yt-dlp found on this machine.
func newMusicLibrary() *musicLibrary {
	return &musicLibrary{
		dir:        musicDir(),
		client:     &http.Client{Timeout: musicImportTimeout},
		maxBytes:   maxMusicBytes,
		lookPath:   exec.LookPath,
		runYTDLP:   runYTDLPCommand,
		candidates: ytdlpCandidates(),
	}
}

// importResult is what the window gets back: the final file name inside the
// library (to highlight it) and its full path.
type importResult struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// importTrack imports one link into the library.
func (l *musicLibrary) importTrack(ctx context.Context, rawURL string) (importResult, error) {
	direct, u, err := classifyMusicURL(rawURL)
	if err != nil {
		return importResult{}, musicErr(http.StatusBadRequest, "%s", err.Error())
	}
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return importResult{}, musicErr(http.StatusInternalServerError, "cannot create the music folder: %v", err)
	}
	ctx, cancel := context.WithTimeout(ctx, musicImportTimeout)
	defer cancel()
	if direct {
		return l.download(ctx, u)
	}
	return l.downloadWithYTDLP(ctx, rawURL)
}

// download fetches a direct audio link and saves it under its URL name.
func (l *musicLibrary) download(ctx context.Context, u *url.URL) (importResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return importResult{}, musicErr(http.StatusBadRequest, "bad link: %v", err)
	}
	client := l.client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return importResult{}, musicErr(http.StatusBadGateway, "download failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return importResult{}, musicErr(http.StatusBadGateway, "download failed: the server answered %s", resp.Status)
	}
	limit := l.maxBytes
	if limit <= 0 {
		limit = maxMusicBytes
	}
	if resp.ContentLength > limit {
		return importResult{}, musicErr(http.StatusBadRequest, "that file is too large (the limit is %d MB)", limit>>20)
	}
	return l.saveStream(resp.Body, sanitizeMusicFile(path.Base(u.Path)))
}

// saveStream writes body into the library under a free name, capped at the
// size limit. The temp file is renamed only after the whole download
// succeeded, so a cut connection cannot leave half a track in the playlist.
func (l *musicLibrary) saveStream(body io.Reader, name string) (importResult, error) {
	limit := l.maxBytes
	if limit <= 0 {
		limit = maxMusicBytes
	}
	tmp, err := os.CreateTemp(l.dir, "import-*.part")
	if err != nil {
		return importResult{}, musicErr(http.StatusInternalServerError, "cannot write to the music folder: %v", err)
	}
	tmpName := tmp.Name()
	defer func() {
		tmp.Close()
		os.Remove(tmpName)
	}()
	n, err := io.Copy(tmp, io.LimitReader(body, limit+1))
	if err != nil {
		return importResult{}, musicErr(http.StatusBadGateway, "download failed: %v", err)
	}
	if n > limit {
		return importResult{}, musicErr(http.StatusBadRequest, "that file is too large (the limit is %d MB)", limit>>20)
	}
	if n == 0 {
		return importResult{}, musicErr(http.StatusBadRequest, "the link returned an empty file")
	}
	if err := tmp.Close(); err != nil {
		return importResult{}, musicErr(http.StatusInternalServerError, "cannot write to the music folder: %v", err)
	}
	final := l.freeName(name)
	dest := filepath.Join(l.dir, final)
	if err := os.Rename(tmpName, dest); err != nil {
		return importResult{}, musicErr(http.StatusInternalServerError, "cannot save the track: %v", err)
	}
	return importResult{Name: final, Path: dest}, nil
}

// freeName keeps an import from silently replacing a track: downloading
// "song.mp3" again lands as "song (2).mp3".
func (l *musicLibrary) freeName(name string) string {
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	candidate := name
	for i := 2; i < 1000; i++ {
		if _, err := os.Stat(filepath.Join(l.dir, candidate)); err != nil {
			return candidate
		}
		candidate = fmt.Sprintf("%s (%d)%s", stem, i, ext)
	}
	return fmt.Sprintf("%s (%d)%s", stem, time.Now().UnixNano(), ext)
}

// pathInside reports whether p is a real entry strictly inside dir. Both are
// cleaned first, so ".." cannot sneak a path out of the folder.
func pathInside(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	if err != nil || rel == "." || filepath.IsAbs(rel) ||
		rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// downloadWithYTDLP imports everything that is not a direct audio file.
// The URL is one argv entry, never a shell word, so a link cannot smuggle a
// command.
func (l *musicLibrary) downloadWithYTDLP(ctx context.Context, rawURL string) (importResult, error) {
	exe := findYTDLP(l.lookPath, l.candidates)
	if exe == "" {
		return importResult{}, musicErr(http.StatusBadRequest, "%s", ytdlpMissing)
	}
	if l.runYTDLP == nil {
		return importResult{}, musicErr(http.StatusInternalServerError, "yt-dlp runner is not configured")
	}
	// yt-dlp downloads into a private staging folder inside the library: a
	// re-import cannot clobber the track already there, and a failed or
	// partial download leaves nothing in the playlist because the whole
	// staging folder is removed on the way out.
	stage, err := os.MkdirTemp(l.dir, "import-*")
	if err != nil {
		return importResult{}, musicErr(http.StatusInternalServerError, "cannot write to the music folder: %v", err)
	}
	defer os.RemoveAll(stage)
	args := []string{
		"-x", "--audio-format", "mp3", "--audio-quality", "0",
		"--no-playlist",
		"--print", "after_move:filepath",
		"-o", filepath.Join(stage, "%(title)s.%(ext)s"),
	}
	args = append(args, jsRuntimeArgs(l.lookPath)...)
	args = append(args, rawURL)
	out, err := l.runYTDLP(ctx, exe, args)
	if err != nil {
		return importResult{}, musicErr(http.StatusBadGateway, "%v", err)
	}
	produced := lastNonEmptyLine(out)
	if produced == "" {
		return importResult{}, musicErr(http.StatusBadGateway, "yt-dlp finished but reported no file path")
	}
	// The printed path must land inside this import's staging folder:
	// yt-dlp is a helper, not an authority on where files go.
	if !pathInside(stage, produced) {
		return importResult{}, musicErr(http.StatusBadGateway, "yt-dlp wrote outside the music folder")
	}
	if _, ok := musicExts[strings.ToLower(path.Ext(produced))]; !ok {
		return importResult{}, musicErr(http.StatusBadGateway, "yt-dlp produced an unsupported file type (%s)", path.Ext(produced))
	}
	name := l.freeName(sanitizeMusicFile(filepath.Base(produced)))
	dest := filepath.Join(l.dir, name)
	if err := os.Rename(produced, dest); err != nil {
		return importResult{}, musicErr(http.StatusInternalServerError, "cannot save the track: %v", err)
	}
	return importResult{Name: name, Path: dest}, nil
}

// deleteTrack removes one track from the library. Only files that pass the
// name allowlist and sit directly in the folder can be removed.
func (l *musicLibrary) deleteTrack(name string) (string, error) {
	name, ok := safeMusicName(name)
	if !ok {
		return "", musicErr(http.StatusBadRequest, "not a track name")
	}
	full := filepath.Join(l.dir, name)
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		return "", musicErr(http.StatusNotFound, "no such track")
	}
	if err := os.Remove(full); err != nil {
		return "", musicErr(http.StatusInternalServerError, "cannot delete the track: %v", err)
	}
	return name, nil
}

// openFolder shows the library in Explorer. Off Windows it is a no-op: the
// response still carries the path so the window can say where it is.
func (l *musicLibrary) openFolder() (string, bool, error) {
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return l.dir, false, musicErr(http.StatusInternalServerError, "cannot create the music folder: %v", err)
	}
	if runtime.GOOS != "windows" {
		return l.dir, false, nil
	}
	// explorer.exe exits non-zero even on success, so Start is the check.
	cmd := exec.Command("explorer.exe", l.dir)
	hideConsole(cmd)
	if err := cmd.Start(); err != nil {
		return l.dir, false, musicErr(http.StatusInternalServerError, "cannot open the folder: %v", err)
	}
	go cmd.Wait()
	return l.dir, true, nil
}

// writeMusicError answers with a JSON error the window can show as-is.
func writeMusicError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	msg := err.Error()
	var me *musicError
	if errors.As(err, &me) {
		status = me.status
		msg = me.msg
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]string{"error": msg})
}

// mountMusic adds the music library endpoints to the API mux, in the same
// guard()/writeJSON style as the rest of the API.
func (a *App) mountMusic(mux *http.ServeMux) {
	lib := newMusicLibrary()

	mux.HandleFunc("/api/music", func(w http.ResponseWriter, r *http.Request) {
		guard(w, func() {
			if r.Method != http.MethodGet {
				http.Error(w, "GET the track list", http.StatusMethodNotAllowed)
				return
			}
			tracks, err := listMusicTracks(lib.dir)
			if err != nil {
				writeMusicError(w, musicErr(http.StatusInternalServerError, "cannot read the music folder: %v", err))
				return
			}
			writeJSON(w, tracks)
		})
	})

	// The audio element's src: the bytes with the right type, range requests
	// included so the element can seek.
	mux.HandleFunc("/api/music/play", func(w http.ResponseWriter, r *http.Request) {
		guard(w, func() {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "GET a track", http.StatusMethodNotAllowed)
				return
			}
			name, ok := safeMusicName(r.URL.Query().Get("name"))
			if !ok {
				writeMusicError(w, musicErr(http.StatusBadRequest, "not a track name"))
				return
			}
			f, err := os.Open(filepath.Join(lib.dir, name))
			if err != nil {
				writeMusicError(w, musicErr(http.StatusNotFound, "no such track"))
				return
			}
			defer f.Close()
			info, err := f.Stat()
			if err != nil || info.IsDir() {
				writeMusicError(w, musicErr(http.StatusNotFound, "no such track"))
				return
			}
			w.Header().Set("Content-Type", musicExts[strings.ToLower(path.Ext(name))])
			http.ServeContent(w, r, name, info.ModTime(), f)
		})
	})

	mux.HandleFunc("/api/music/import", func(w http.ResponseWriter, r *http.Request) {
		guard(w, func() {
			if r.Method != http.MethodPost {
				http.Error(w, "POST a link", http.StatusMethodNotAllowed)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
			var req struct {
				URL string `json:"url"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeMusicError(w, musicErr(http.StatusBadRequest, "bad request: %v", err))
				return
			}
			res, err := lib.importTrack(r.Context(), req.URL)
			if err != nil {
				writeMusicError(w, err)
				return
			}
			writeJSON(w, res)
		})
	})

	mux.HandleFunc("/api/music/delete", func(w http.ResponseWriter, r *http.Request) {
		guard(w, func() {
			if r.Method != http.MethodPost {
				http.Error(w, "POST a track name", http.StatusMethodNotAllowed)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
			var req struct {
				Name string `json:"name"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeMusicError(w, musicErr(http.StatusBadRequest, "bad request: %v", err))
				return
			}
			name, err := lib.deleteTrack(req.Name)
			if err != nil {
				writeMusicError(w, err)
				return
			}
			writeJSON(w, map[string]any{"ok": true, "name": name})
		})
	})

	mux.HandleFunc("/api/music/open-folder", func(w http.ResponseWriter, r *http.Request) {
		guard(w, func() {
			if r.Method != http.MethodPost {
				http.Error(w, "POST to open the folder", http.StatusMethodNotAllowed)
				return
			}
			dir, opened, err := lib.openFolder()
			if err != nil {
				writeMusicError(w, err)
				return
			}
			writeJSON(w, map[string]any{"path": dir, "opened": opened})
		})
	})
}
