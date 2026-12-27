package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/nodeapi"
	"github.com/Flockadoo/flockadoo/pkg/version"
)

const newBinary = "the new flockadoo"

// aRelease is version 1.4.0 as GitHub has it: its files, by their name. Without a binary in the zip an update
// cannot get as far as replacing the program it runs in, whatever is wrong with the code.
func aRelease(t *testing.T, withBinary bool) map[string]string {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	if withBinary {
		f, err := w.Create(strings.TrimSuffix(assetName(), ".zip"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(f, newBinary); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return map[string]string{assetName(): b.String(), "checksums.txt": "\n" + sumOf("other") + "  other.zip\n" + sumOf(b.String()) + "  " + assetName() + "\nsigned\n"}
}

func sumOf(s string) string {
	h := sha256.Sum256([]byte(s))
	return strings.ToUpper(hex.EncodeToString(h[:]))
}

// github answers for the release's own address and nothing else.
type github map[string]string

func (g github) RoundTrip(r *http.Request) (*http.Response, error) {
	name, ok := strings.CutPrefix(r.URL.String(), "https://github.com/"+githubRepo+"/releases/download/v1.4.0/")
	if !ok {
		return nil, errors.New("not the release: " + r.URL.String())
	}
	body, ok := g[name]
	status := http.StatusOK
	if !ok {
		status = http.StatusNotFound
	}
	if body == "cut off" {
		return &http.Response{StatusCode: status, Body: io.NopCloser(io.MultiReader(strings.NewReader("PK"), brokenLine{})), Request: r}, nil
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

type brokenLine struct{}

func (brokenLine) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

// updating makes this client 1.0.0 with these files on GitHub. It returns a server that publishes 1.4.0 and a
// config whose client does not run.
func updating(t *testing.T, files map[string]string) (server, configPath string) {
	t.Helper()
	oldVersion, oldClient := version.Version, downloadClient
	t.Cleanup(func() { version.Version, downloadClient = oldVersion, oldClient })
	version.Version, downloadClient = "1.0.0", &http.Client{Transport: github(files)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"latest":"1.4.0","min_supported":"0.9.0"}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, configOnPort(t, closedPort(t))
}

func closedPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

func configOnPort(t *testing.T, port int) string {
	t.Helper()
	cfg := config.Defaults()
	cfg.Server.Port = port
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	return path
}

// The update ends at the first thing that is wrong, before this program's file is touched.
func TestWhatStopsAnUpdate(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(files map[string]string)
		want   string
	}{
		{"no build for this platform", func(f map[string]string) { delete(f, assetName()) }, assetName() + " returned 404"},
		{"the line breaks", func(f map[string]string) { f[assetName()] = "cut off" }, "unexpected EOF"},
		{"no checksums", func(f map[string]string) { delete(f, "checksums.txt") }, "download checksums: download https://github.com/"},
		{"no checksum for this build", func(f map[string]string) { f["checksums.txt"] = sumOf("x") + "  other.zip\n" + assetName() + "\n" }, "checksums.txt has no entry for " + assetName()},
		{"another file than the checksum's", func(f map[string]string) { f["checksums.txt"] = sumOf("x") + "  " + assetName() }, "checksum mismatch for " + assetName()},
		{"no zip", func(f map[string]string) {
			f[assetName()] = "text"
			f["checksums.txt"] = sumOf("text") + "  " + assetName()
		}, "zip: not a valid zip file"},
		{"no program in the zip", func(map[string]string) {}, "zip did not contain " + strings.TrimSuffix(assetName(), ".zip")},
	} {
		files := aRelease(t, false)
		c.change(files)
		server, configPath := updating(t, files)
		var out bytes.Buffer
		err := Apply(context.Background(), server, configPath, false, &out)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
		if strings.Contains(out.String(), "Updated") {
			t.Errorf("%s: said %q", c.name, out.String())
		}
	}
}

// A download that could not be opened or stored is an error, not an empty file.
func TestADownloadThatCannotBeStored(t *testing.T) {
	updating(t, aRelease(t, false))
	ctx := context.Background()
	const address = "https://github.com/" + githubRepo + "/releases/download/v1.4.0/checksums.txt"
	if err := download(ctx, address, filepath.Join(t.TempDir(), "missing", "file")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no folder: %v", err)
	}
	for _, url := range []string{"https://github.com/other/repo/x.zip", "://"} {
		if err := download(ctx, url, filepath.Join(t.TempDir(), "file")); err == nil {
			t.Errorf("%s: no error", url)
		}
	}
	if err := verifyChecksum(ctx, Release{Latest: "1.4.0"}, assetName(), filepath.Join(t.TempDir(), "gone.zip")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no zip to check: %v", err)
	}
	if err := verifyChecksum(ctx, Release{Latest: "1.4.0"}, assetName(), t.TempDir()); err == nil || strings.Contains(err.Error(), "mismatch") {
		t.Errorf("a zip that cannot be read: %v", err)
	}
}

// The binary is tens of MB, so a slow line gets minutes; a dead one does not get forever.
func TestADownloadHasTimeButNotForever(t *testing.T) {
	if got := downloadClient.Timeout; got < 5*time.Minute || got > time.Hour {
		t.Errorf("a download has %s", got)
	}
}

// A client that runs is not replaced. One that cannot be told to run is not in the way.
func TestWhetherTheClientRuns(t *testing.T) {
	status := http.StatusOK
	silent := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status == 0 {
			select {
			case <-silent:
			case <-r.Context().Done():
			}
			return
		}
		if r.URL.Path != "/api/status" {
			t.Errorf("asked for %s", r.URL.Path)
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(silent) })
	path := configOnPort(t, srv.Listener.Addr().(*net.TCPAddr).Port)

	server, _ := updating(t, nil)
	if err := Apply(context.Background(), server, path, false, io.Discard); err == nil || !strings.Contains(err.Error(), "flockadoo is running. Stop it") {
		t.Errorf("a running client: %v", err)
	}
	// Asking whether there is an update does not need it stopped.
	var out bytes.Buffer
	if err := Apply(context.Background(), server, path, true, &out); err != nil || !strings.Contains(out.String(), "Update available: 1.0.0 -> 1.4.0.") {
		t.Errorf("a check: %v, said %q", err, out.String())
	}

	home := t.TempDir()
	setHome := func(dir string) {
		t.Setenv("HOME", dir)
		t.Setenv("USERPROFILE", dir)
	}
	setHome(home)
	usual := filepath.Join(home, ".config", "flockadoo", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(usual), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(usual, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(t.TempDir(), "broken.yaml")
	if err := os.WriteFile(broken, []byte("server: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(name, path string, want bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if running, err := daemonRunning(ctx, path); running != want || err != nil {
			t.Errorf("%s: running %v, %v; want %v", name, running, err, want)
		}
	}
	check("the usual config", "", true)
	check("a config that does not load", broken, false)
	check("nothing on the port", configOnPort(t, closedPort(t)), false)
	setHome("")
	check("no home", "", false)
	status = http.StatusNotFound
	check("another program on the port", path, false)
	status = 0
	start := time.Now()
	check("a program that does not answer", path, false)
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("waited %s for a program that does not answer", took)
	}
}

// What the console and the tray show follows the server's release.
func TestTheReleaseIsRemembered(t *testing.T) {
	old := version.Version
	version.Version = "1.2.0"
	t.Cleanup(func() { version.Version = old; nodeapi.NoteLatest("") })
	for _, c := range []struct {
		rel  Release
		want nodeapi.UpdateStatus
	}{
		{Release{Latest: "1.4.0", Min: "1.3.0"}, nodeapi.UpdateRequired},
		{Release{Latest: "1.4.0", Min: "1.2.0"}, nodeapi.UpdateAvailable},
		{Release{Latest: "1.2.0", Min: "1.0.0"}, nodeapi.UpdateCurrent},
	} {
		Remember(c.rel)
		if got := nodeapi.State(); got.Status != c.want || got.Latest != c.rel.Latest {
			t.Errorf("%+v: remembered %+v, want %s", c.rel, got, c.want)
		}
	}
}

// Before a version is known the address is GitHub's own link to the newest release; a version has one v.
func TestTheReleasesAddress(t *testing.T) {
	const base = "https://github.com/" + githubRepo + "/releases/"
	for latest, want := range map[string]string{"": base + "latest/download/", "1.4.0": base + "download/v1.4.0/", "v1.4.0": base + "download/v1.4.0/"} {
		if got := assetURL(Release{Latest: latest}, "a.zip"); got != want+"a.zip" {
			t.Errorf("%q: %s, want %sa.zip", latest, got, want)
		}
		if got := checksumURL(Release{Latest: latest}); got != want+"checksums.txt" {
			t.Errorf("%q: checksums at %s, want %schecksums.txt", latest, got, want)
		}
	}
}

// A copy that fails leaves no half of a file behind, and the reason given is why the move failed.
func TestAMoveThatFails(t *testing.T) {
	old := renameFile
	moved := errors.New("invalid cross-device link")
	renameFile = func(string, string) error { return moved }
	t.Cleanup(func() { renameFile = old })
	dst := filepath.Join(t.TempDir(), "dst")
	for name, src := range map[string]string{"nothing to move": filepath.Join(t.TempDir(), "gone"), "a folder": t.TempDir()} {
		if err := moveFile(src, dst); !errors.Is(err, moved) {
			t.Errorf("%s: %v, want %v", name, err, moved)
		}
		if err := copyRegularFile(src, dst); err == nil {
			t.Errorf("%s: copied", name)
		}
		if _, err := os.Stat(dst); !os.IsNotExist(err) {
			t.Errorf("%s: left %s behind (%v)", name, dst, err)
		}
	}
}

// The tests below let a copy of this test program, in a temporary folder, replace itself: the updater works
// on the file it runs from, which must not be this one.
const childEnv = "FLOCKADOO_TEST_UPDATE_CHILD"

func TestTheCopyThatUpdatesItself(t *testing.T) {
	switch os.Getenv(childEnv) {
	case "update", "update without a move":
		server, configPath := updating(t, aRelease(t, true))
		if os.Getenv(childEnv) == "update without a move" {
			renameFile = func(string, string) error { return nil }
		}
		if err := Apply(context.Background(), server, configPath, false, os.Stdout); err != nil {
			t.Fatalf("update failed: %v", err)
		}
	case "install nothing":
		if err := replaceExecutable(filepath.Join(t.TempDir(), "gone")); err != nil {
			t.Fatalf("install failed: %v", err)
		}
	case "clean up":
		RemoveStaleBackup()
	}
}

// installed copies this test program to a folder of its own.
func installed(t *testing.T) (exe string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	exe = filepath.Join(t.TempDir(), "flockadoo")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	if err := os.WriteFile(exe, raw, 0o700); err != nil {
		t.Fatal(err)
	}
	return exe
}

func runCopy(t *testing.T, exe, what string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestTheCopyThatUpdatesItself$", "-test.v")
	cmd.Env = append(os.Environ(), childEnv+"="+what)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func filesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// The program's file is the new release's afterwards, and can be run. Windows keeps the old one beside it.
func TestTheProgramReplacesItself(t *testing.T) {
	exe := installed(t)
	start := exe
	if runtime.GOOS != "windows" { // started through a link, as from /usr/local/bin
		start = filepath.Join(t.TempDir(), "flockadoo")
		if err := os.Symlink(exe, start); err != nil {
			t.Fatal(err)
		}
	}
	out, err := runCopy(t, start, "update")
	if err != nil || !strings.Contains(out, "Updated to 1.4.0. Restart flockadoo.") {
		t.Fatalf("%v: %s", err, out)
	}
	if raw, err := os.ReadFile(exe); err != nil || string(raw) != newBinary {
		t.Errorf("the program is %d bytes, %v; want the new release", len(raw), err)
	}
	want := []string{filepath.Base(exe)}
	if runtime.GOOS == "windows" {
		want = append(want, filepath.Base(exe)+".old")
	} else {
		if st, err := os.Stat(exe); err != nil || st.Mode().Perm() != 0o755 {
			t.Errorf("mode %v, %v; want 0755", st.Mode(), err)
		}
		if to, err := os.Readlink(start); err != nil || to != exe {
			t.Errorf("the link leads to %q, %v; want it kept", to, err)
		}
	}
	if got := filesIn(t, filepath.Dir(exe)); !slices.Equal(got, want) {
		t.Errorf("the folder has %q, want %q", got, want)
	}
}

// Without the right to change the folder the old program stays, and the error says to use sudo.
func TestAnUpdateWithoutTheRightToInstall(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder this user cannot write") //nolint:forbidigo // a mode does not stop root, nor anyone on Windows
	}
	exe := installed(t)
	before, err := os.Stat(exe)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(exe)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	out, err := runCopy(t, exe, "update")
	if err == nil || !strings.Contains(out, "run: sudo flockadoo update") || strings.Contains(out, "Updated to") {
		t.Errorf("%v: %s", err, out)
	}
	if after, err := os.Stat(exe); err != nil || !os.SameFile(before, after) || after.Size() != before.Size() {
		t.Errorf("the old program did not stay: %v", err)
	}
}

// When the new program does not get in place the old one is still there, on its own, and nothing says "updated".
func TestAFailedInstallKeepsTheOldProgram(t *testing.T) {
	for what, want := range map[string]string{
		"update without a move": "update failed: install new binary: rename ",
		"install nothing":       "install failed: chmod ",
	} {
		exe := installed(t)
		before, err := os.Stat(exe)
		if err != nil {
			t.Fatal(err)
		}
		out, err := runCopy(t, exe, what)
		if err == nil || !strings.Contains(out, want) || strings.Contains(out, "Updated to") {
			t.Errorf("%s: %v: %s", what, err, out)
		}
		if after, err := os.Stat(exe); err != nil || after.Size() != before.Size() {
			t.Errorf("%s: the old program did not stay: %v", what, err)
		}
		if got := filesIn(t, filepath.Dir(exe)); !slices.Equal(got, []string{filepath.Base(exe)}) {
			t.Errorf("%s: the folder has %q", what, got)
		}
	}
}

func TestTheOldProgramIsRemovedAtTheNextStart(t *testing.T) {
	exe := installed(t)
	if err := os.WriteFile(exe+".old", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runCopy(t, exe, "clean up"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got, want := filesIn(t, filepath.Dir(exe)), []string{filepath.Base(exe)}; !slices.Equal(got, want) {
		t.Errorf("the folder has %q, want %q", got, want)
	}
}
