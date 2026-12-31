package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// testLibrary is a library in a throwaway folder with the impure edges
// stubbed out: no network, no yt-dlp, no real %LOCALAPPDATA%.
func testLibrary(t *testing.T) *musicLibrary {
	t.Helper()
	return &musicLibrary{
		dir:      t.TempDir(),
		client:   &http.Client{Timeout: 10 * time.Second},
		maxBytes: maxMusicBytes,
		lookPath: func(string) (string, error) { return "", errors.New("not found") },
	}
}

// musicStatus pulls the HTTP status out of a musicError.
func musicStatus(t *testing.T, err error) int {
	t.Helper()
	var me *musicError
	if !errors.As(err, &me) {
		t.Fatalf("error %v is not a musicError", err)
	}
	return me.status
}

func TestMusicDirUsesLocalAppData(t *testing.T) {
	base := t.TempDir()
	t.Setenv("LOCALAPPDATA", base)
	if got, want := musicDir(), filepath.Join(base, "mech", "music"); got != want {
		t.Fatalf("musicDir = %q, want %q", got, want)
	}
}

func TestSanitizeMusicName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"song.mp3", "song.mp3"},
		{"  spaced  out  ", "spaced out"},
		{`a:b*c?d"e<f>g|h`, "abcdefgh"},
		{`..\..\secrets.mp3`, "secrets.mp3"}, // backslashes stripped, base kept
		{"dir/sub/song.mp3", "song.mp3"},
		{"tab\there", "tab here"},
		{"bell\x07name", "bellname"},
		{"trailing...", "trailing"},
		{"...", "track"},
		{"", "track"},
		{"CON", "_CON"},
		{"com1.mp3", "_com1.mp3"},
	}
	for _, c := range cases {
		if got := sanitizeMusicName(c.in); got != c.want {
			t.Errorf("sanitizeMusicName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSanitizeMusicFile(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Artist - Song.mp3", "Artist - Song.mp3"},
		{"Artist: Song <live>.mp3", "Artist Song live.mp3"},
		{"Song.MLP.MSG.M4A", "Song.MLP.MSG.m4a"},
		{"song", "song.mp3"},     // no extension: the importer's canonical output
		{"song.exe", "song.mp3"}, // unsupported extension: never served as audio
		{"..hidden.mp3", "hidden.mp3"},
		{"", "track.mp3"},
	}
	for _, c := range cases {
		if got := sanitizeMusicFile(c.in); got != c.want {
			t.Errorf("sanitizeMusicFile(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSafeMusicName(t *testing.T) {
	good := []string{"song.mp3", "A b.FLAC", "x.ogg"}
	for _, name := range good {
		if got, ok := safeMusicName(name); !ok || got != name {
			t.Errorf("safeMusicName(%q) = %q/%v, want accepted", name, got, ok)
		}
	}
	bad := []string{"", "..", ".", `..\..\x.mp3`, `dir/x.mp3`, `dir\x.mp3`, "x.exe", "x", "x.mp3.txt"}
	for _, name := range bad {
		if got, ok := safeMusicName(name); ok {
			t.Errorf("safeMusicName(%q) accepted as %q", name, got)
		}
	}
}

func TestListMusicTracks(t *testing.T) {
	dir := t.TempDir()
	files := map[string]int{
		"b Song.MP3": 3,
		"a song.mp3": 1,
		"track.flac": 5,
	}
	for name, size := range files {
		if err := os.WriteFile(filepath.Join(dir, name), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Neither of these belongs in the playlist.
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "album.mp3"), 0o700); err != nil {
		t.Fatal(err)
	}

	tracks, err := listMusicTracks(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tr := range tracks {
		names = append(names, tr.Name)
	}
	// Sorted case-insensitively, so "a song" sorts before "b Song".
	if want := []string{"a song.mp3", "b Song.MP3", "track.flac"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("names = %v, want %v", names, want)
	}
	if tracks[0].Size != 1 || tracks[1].Size != 3 || tracks[2].Size != 5 {
		t.Fatalf("sizes = %d/%d/%d, want 1/3/5", tracks[0].Size, tracks[1].Size, tracks[2].Size)
	}
}

func TestListMusicTracksMissingDirIsEmpty(t *testing.T) {
	tracks, err := listMusicTracks(filepath.Join(t.TempDir(), "nope"))
	if err != nil {
		t.Fatal(err)
	}
	if tracks == nil || len(tracks) != 0 {
		t.Fatalf("tracks = %#v, want an empty non-nil slice", tracks)
	}
}

func TestClassifyMusicURL(t *testing.T) {
	cases := []struct {
		in     string
		direct bool
		bad    bool
	}{
		{"https://example.com/song.mp3", true, false},
		{"http://example.com/a/b/Track.M4A", true, false},
		{"https://example.com/song.flac?token=1", true, false},
		{"https://www.youtube.com/watch?v=abc", false, false},
		{"https://vm.tiktok.com/xyz/", false, false},
		{"  https://example.com/song.wav  ", true, false},
		{"ftp://example.com/song.mp3", false, true},
		{"javascript:alert(1)", false, true},
		{"not a url", false, true},
		{"", false, true},
	}
	for _, c := range cases {
		direct, _, err := classifyMusicURL(c.in)
		if c.bad {
			if err == nil {
				t.Errorf("classifyMusicURL(%q) accepted, want an error", c.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("classifyMusicURL(%q): %v", c.in, err)
			continue
		}
		if direct != c.direct {
			t.Errorf("classifyMusicURL(%q) direct = %v, want %v", c.in, direct, c.direct)
		}
	}
}

func TestLastLines(t *testing.T) {
	in := "[download]  10%\r[download] 100%\r\nERROR: video unavailable\r\n"
	if got, want := lastLines(in, 2), "[download] 100%\nERROR: video unavailable"; got != want {
		t.Fatalf("lastLines = %q, want %q", got, want)
	}
}

func TestImportDirectDownload(t *testing.T) {
	payload := []byte("ID3 fake mp3 bytes")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mix/Artist - Track.mp3" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Write(payload)
	}))
	defer srv.Close()

	lib := testLibrary(t)
	res, err := lib.importTrack(context.Background(), srv.URL+"/mix/Artist - Track.mp3")
	if err != nil {
		t.Fatal(err)
	}
	if res.Name != "Artist - Track.mp3" {
		t.Fatalf("name = %q", res.Name)
	}
	if res.Path != filepath.Join(lib.dir, res.Name) {
		t.Fatalf("path = %q, want inside %q", res.Path, lib.dir)
	}
	got, err := os.ReadFile(res.Path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(payload) {
		t.Fatalf("saved bytes = %q, want %q", got, payload)
	}
	// A second import of the same link must not replace the first track.
	res2, err := lib.importTrack(context.Background(), srv.URL+"/mix/Artist - Track.mp3")
	if err != nil {
		t.Fatal(err)
	}
	if res2.Name != "Artist - Track (2).mp3" {
		t.Fatalf("second import name = %q, want a suffixed name", res2.Name)
	}
}

func TestImportDirectTooLarge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("0123456789"))
	}))
	defer srv.Close()

	lib := testLibrary(t)
	lib.maxBytes = 5
	_, err := lib.importTrack(context.Background(), srv.URL+"/big.mp3")
	if err == nil {
		t.Fatal("oversized import succeeded")
	}
	if got := musicStatus(t, err); got != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", got)
	}
	left, _ := os.ReadDir(lib.dir)
	if len(left) != 0 {
		t.Fatalf("failed import left %d files behind", len(left))
	}
}

func TestImportDirectHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "gone", http.StatusNotFound)
	}))
	defer srv.Close()

	lib := testLibrary(t)
	_, err := lib.importTrack(context.Background(), srv.URL+"/missing.mp3")
	if err == nil || musicStatus(t, err) != http.StatusBadGateway {
		t.Fatalf("err = %v, want a 502", err)
	}
}

func TestImportRejectsBadScheme(t *testing.T) {
	lib := testLibrary(t)
	for _, link := range []string{"file:///C:/secret.mp3", "javascript:alert(1)", ""} {
		if _, err := lib.importTrack(context.Background(), link); err == nil || musicStatus(t, err) != http.StatusBadRequest {
			t.Fatalf("import(%q) err = %v, want a 400", link, err)
		}
	}
}

func TestImportYTDLPMissing(t *testing.T) {
	lib := testLibrary(t)
	_, err := lib.importTrack(context.Background(), "https://www.youtube.com/watch?v=abc")
	if err == nil {
		t.Fatal("import without yt-dlp succeeded")
	}
	if got := musicStatus(t, err); got != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", got)
	}
	if !strings.Contains(err.Error(), "yt-dlp is required") || !strings.Contains(err.Error(), "winget install yt-dlp") {
		t.Fatalf("error %q does not carry the install hint", err)
	}
}

// writeYTDLPFile is the fake downloader's output side: it writes filename
// into the folder named by the -o template, the way yt-dlp saves into the
// staging folder it was handed, and returns the path it "printed".
func writeYTDLPFile(t *testing.T, args []string, filename string, payload []byte) string {
	t.Helper()
	for i, a := range args {
		if a == "-o" && i+1 < len(args) {
			dir := filepath.Dir(args[i+1])
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(dir, filename)
			if err := os.WriteFile(p, payload, 0o600); err != nil {
				t.Fatal(err)
			}
			return p
		}
	}
	t.Fatal("yt-dlp was not given an output template")
	return ""
}

func TestImportYTDLPPipeline(t *testing.T) {
	lib := testLibrary(t)
	lib.lookPath = func(name string) (string, error) { return `C:\tools\yt-dlp.exe`, nil }
	const link = "https://www.youtube.com/watch?v=abc&x=$(rm -rf /)"
	var gotExe string
	var gotArgs []string
	lib.runYTDLP = func(ctx context.Context, exe string, args []string) (string, error) {
		gotExe, gotArgs = exe, args
		// yt-dlp writes the title as-is; the extra spaces and the dot before
		// the extension are what the library must clean up.
		written := writeYTDLPFile(t, args, "Café  Artist - Song .mp3", []byte("audio"))
		return "some log line\n" + written + "\n", nil
	}

	res, err := lib.importTrack(context.Background(), link)
	if err != nil {
		t.Fatal(err)
	}
	if gotExe != `C:\tools\yt-dlp.exe` {
		t.Fatalf("exe = %q", gotExe)
	}
	if res.Name != "Café Artist - Song.mp3" {
		t.Fatalf("name = %q, want the sanitized title", res.Name)
	}
	if _, err := os.Stat(res.Path); err != nil {
		t.Fatalf("final track missing: %v", err)
	}
	// The URL is data: exactly one argv entry, never a shell word.
	if got := gotArgs[len(gotArgs)-1]; got != link {
		t.Fatalf("last arg = %q, want the URL untouched", got)
	}
	joined := strings.Join(gotArgs, " ")
	if !strings.Contains(joined, "--no-playlist") || !strings.Contains(joined, "--audio-format mp3") {
		t.Fatalf("args = %v, want the audio extraction flags", gotArgs)
	}
	outTemplate := ""
	for i, arg := range gotArgs {
		if arg == "-o" && i+1 < len(gotArgs) {
			outTemplate = gotArgs[i+1]
		}
		if arg != link && strings.Contains(arg, link) {
			t.Fatalf("the URL was glued into another argument: %q", arg)
		}
	}
	if want := "%(title)s.%(ext)s"; filepath.Base(outTemplate) != want {
		t.Fatalf("output template = %q, want the %q leaf", outTemplate, want)
	}
	// The template must point into a staging folder inside the library, not
	// straight at the library itself, or a re-import could overwrite a track.
	stage := filepath.Dir(outTemplate)
	if stage == lib.dir || !pathInside(lib.dir, stage) {
		t.Fatalf("output folder = %q, want a staging folder inside %q", stage, lib.dir)
	}
	// Only the final track remains: the staging folder is gone.
	left, err := os.ReadDir(lib.dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 1 || left[0].Name() != res.Name {
		t.Fatalf("library after import = %v, want only %q", left, res.Name)
	}
}

// Re-importing a title that already exists must keep the old track intact
// and land the new download beside it under a free name.
func TestImportYTDLPDoesNotOverwriteExisting(t *testing.T) {
	lib := testLibrary(t)
	lib.lookPath = func(string) (string, error) { return "yt-dlp", nil }
	if err := os.WriteFile(filepath.Join(lib.dir, "Same Song.mp3"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	lib.runYTDLP = func(ctx context.Context, exe string, args []string) (string, error) {
		return writeYTDLPFile(t, args, "Same Song.mp3", []byte("new")) + "\n", nil
	}
	res, err := lib.importTrack(context.Background(), "https://youtu.be/abc")
	if err != nil {
		t.Fatal(err)
	}
	if res.Name != "Same Song (2).mp3" {
		t.Fatalf("name = %q, want the free suffixed name", res.Name)
	}
	old, err := os.ReadFile(filepath.Join(lib.dir, "Same Song.mp3"))
	if err != nil || string(old) != "old" {
		t.Fatalf("existing track = %q/%v, want it untouched", old, err)
	}
	got, err := os.ReadFile(res.Path)
	if err != nil || string(got) != "new" {
		t.Fatalf("imported track = %q/%v, want the new bytes", got, err)
	}
}

// A failed yt-dlp run must not leave its staging folder (or a half-written
// track) in the library.
func TestImportYTDLPFailureCleansStaging(t *testing.T) {
	lib := testLibrary(t)
	lib.lookPath = func(string) (string, error) { return "yt-dlp", nil }
	lib.runYTDLP = func(ctx context.Context, exe string, args []string) (string, error) {
		writeYTDLPFile(t, args, "Half Song.mp3", []byte("partial"))
		return "", errors.New("yt-dlp failed: network unreachable")
	}
	if _, err := lib.importTrack(context.Background(), "https://youtu.be/abc"); err == nil {
		t.Fatal("failed yt-dlp run reported success")
	}
	left, err := os.ReadDir(lib.dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Fatalf("failed import left %d entries behind: %v", len(left), left)
	}
}

// A title that merely starts with dots is still inside the folder: only a
// real ".." path element is outside.
func TestImportYTDLPDotTitleStaysInside(t *testing.T) {
	lib := testLibrary(t)
	lib.lookPath = func(string) (string, error) { return "yt-dlp", nil }
	lib.runYTDLP = func(ctx context.Context, exe string, args []string) (string, error) {
		return writeYTDLPFile(t, args, "..intro.mp3", []byte("x")) + "\n", nil
	}
	res, err := lib.importTrack(context.Background(), "https://youtu.be/abc")
	if err != nil {
		t.Fatal(err)
	}
	if res.Name != "intro.mp3" {
		t.Fatalf("name = %q, want the leading dots trimmed", res.Name)
	}
}

func TestImportYTDLPOutsideFolderRefused(t *testing.T) {
	lib := testLibrary(t)
	lib.lookPath = func(string) (string, error) { return "yt-dlp", nil }
	outside := filepath.Join(t.TempDir(), "evil.mp3")
	lib.runYTDLP = func(ctx context.Context, exe string, args []string) (string, error) {
		if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
			return "", err
		}
		return outside + "\n", nil
	}
	_, err := lib.importTrack(context.Background(), "https://youtu.be/abc")
	if err == nil || !strings.Contains(err.Error(), "outside the music folder") {
		t.Fatalf("err = %v, want the outside-folder refusal", err)
	}
}

func TestImportYTDLPUnsupportedTypeRefused(t *testing.T) {
	lib := testLibrary(t)
	lib.lookPath = func(string) (string, error) { return "yt-dlp", nil }
	lib.runYTDLP = func(ctx context.Context, exe string, args []string) (string, error) {
		return writeYTDLPFile(t, args, "video.webm", []byte("x")) + "\n", nil
	}
	_, err := lib.importTrack(context.Background(), "https://youtu.be/abc")
	if err == nil || !strings.Contains(err.Error(), "unsupported file type") {
		t.Fatalf("err = %v, want the unsupported-type refusal", err)
	}
}

// pip install --user drops yt-dlp under Roaming\Python\<version>\Scripts,
// which is usually not on PATH; discovery must still find it.
func TestYTDLPCandidatesFindsPipLauncher(t *testing.T) {
	local, roaming, home := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("APPDATA", roaming)
	t.Setenv("USERPROFILE", home)
	pipExe := filepath.Join(roaming, "Python", "Python312", "Scripts", "yt-dlp.exe")
	if err := os.MkdirAll(filepath.Dir(pipExe), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pipExe, []byte("fake"), 0o600); err != nil {
		t.Fatal(err)
	}
	notFound := func(string) (string, error) { return "", errors.New("not found") }
	if got := findYTDLP(notFound, ytdlpCandidates()); got != pipExe {
		t.Fatalf("findYTDLP = %q, want the pip user launcher %q", got, pipExe)
	}
}

// jsRuntimeArgs enables the installed JS runtime for yt-dlp's YouTube
// challenge solver, preferring deno (yt-dlp's default) then node then bun.
func TestJSRuntimeArgs(t *testing.T) {
	notFound := func(string) (string, error) { return "", errors.New("not found") }
	if got := jsRuntimeArgs(notFound); len(got) != 0 {
		t.Fatalf("jsRuntimeArgs(notFound) = %v, want no flags", got)
	}
	if got := jsRuntimeArgs(nil); len(got) != 0 {
		t.Fatalf("jsRuntimeArgs(nil) = %v, want no flags", got)
	}
	only := func(name string) (string, error) {
		if name == "node" {
			return `C:\Program Files\nodejs\node.exe`, nil
		}
		return "", errors.New("not found")
	}
	if got := jsRuntimeArgs(only); !reflect.DeepEqual(got, []string{"--js-runtimes", "node"}) {
		t.Fatalf("jsRuntimeArgs(only node) = %v, want --js-runtimes node", got)
	}
}

// A launcher installed beside the interpreter (pip install without --user)
// is found the same way.
func TestYTDLPCandidatesFindsLocalPythonLauncher(t *testing.T) {
	local, roaming, home := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("APPDATA", roaming)
	t.Setenv("USERPROFILE", home)
	pipExe := filepath.Join(local, "Programs", "Python", "Python312", "Scripts", "yt-dlp.exe")
	if err := os.MkdirAll(filepath.Dir(pipExe), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pipExe, []byte("fake"), 0o600); err != nil {
		t.Fatal(err)
	}
	notFound := func(string) (string, error) { return "", errors.New("not found") }
	if got := findYTDLP(notFound, ytdlpCandidates()); got != pipExe {
		t.Fatalf("findYTDLP = %q, want the local Python launcher %q", got, pipExe)
	}
}

func TestDeleteTrack(t *testing.T) {
	lib := testLibrary(t)
	name := "gone.mp3"
	if err := os.WriteFile(filepath.Join(lib.dir, name), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := lib.deleteTrack(name); err != nil || got != name {
		t.Fatalf("deleteTrack = %q/%v", got, err)
	}
	if _, err := os.Stat(filepath.Join(lib.dir, name)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("track still there: %v", err)
	}
	// Nothing outside the allowlist can be named, even if it exists.
	outside := filepath.Join(filepath.Dir(lib.dir), "outside.mp3")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(outside)
	if _, err := lib.deleteTrack("../outside.mp3"); err == nil || musicStatus(t, err) != http.StatusBadRequest {
		t.Fatalf("traversal delete err = %v, want a 400", err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("outside file was touched: %v", err)
	}
	if _, err := lib.deleteTrack("missing.mp3"); err == nil || musicStatus(t, err) != http.StatusNotFound {
		t.Fatalf("missing delete err = %v, want a 404", err)
	}
}
