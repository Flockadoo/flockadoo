package winglink

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What the daemon logged after a point in its log, at most the last 32 KiB of it.
func TestWhatTheDaemonLoggedSince(t *testing.T) {
	path := filepath.Join(t.TempDir(), "winglinkd.log")
	if got := fileSize(path) + fileSize(""); got != 0 {
		t.Errorf("no log: size %d", got)
	}
	if got := readFrom(path, 0); got != "" {
		t.Errorf("no log: %q", got)
	}
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("before, after")
	if got := fileSize(path); got != 13 {
		t.Errorf("size %d, want 13", got)
	}
	for off, want := range map[int64]string{0: "before, after", 8: "after", 13: "", 14: ""} { // 14: the log was cut
		if got := readFrom(path, off); got != want {
			t.Errorf("from %d: %q, want %q", off, got, want)
		}
	}
	last := strings.Repeat("x", 32<<10-3) + "end"
	write("before, " + "too much" + last)
	if got := readFrom(path, 8); got != last {
		t.Errorf("a long log: %d bytes ending in %q, want the last %d", len(got), got[max(0, len(got)-3):], len(last))
	}
	if got := readFrom(path, fileSize(path)-3); got != "end" {
		t.Errorf("a short end of a long log: %d bytes, want end", len(got))
	}
}

func TestTheEndOfALog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "winglinkd.log")
	if got := tailFile(path, 5); got != "" {
		t.Errorf("no log: %q", got)
	}
	for body, want := range map[string]string{" \n": "", "abc\n": "abc", "abcde\n": "abcde", " abcdefg \n": "cdefg"} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := tailFile(path, 5); got != want {
			t.Errorf("%q: %q, want %q", body, got, want)
		}
	}
}

// The daemon's output is added to its log; without a place for a log it is dropped.
func TestTheDaemonsLogIsAddedTo(t *testing.T) {
	home := t.TempDir()
	setHome := func(dir string) {
		t.Setenv("HOME", dir)
		t.Setenv("USERPROFILE", dir)
	}
	log := func(line string) {
		t.Helper()
		f := openDaemonLog()
		if _, err := io.WriteString(f, line); err != nil {
			t.Errorf("write: %v", err)
		}
		if err := f.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	}
	setHome(home)
	log("one\n")
	log("two\n")
	path := filepath.Join(home, ".local", "state", "flockadoo", "log", "winglinkd.log")
	if got, err := os.ReadFile(path); err != nil || string(got) != "one\ntwo\n" {
		t.Errorf("log %q, %v", got, err)
	}
	if got := daemonLogPath(); got != path {
		t.Errorf("path %q, want %q", got, path)
	}

	setHome(path) // a file, so no directory can be made in it
	log("dropped")
	setHome("")
	if got := daemonLogPath(); got != "" {
		t.Errorf("without a home: path %q", got)
	}
	log("dropped")
}

// The binaries are tens of MB: a slow line gets minutes, not seconds.
func TestADownloadHasTime(t *testing.T) {
	if got := downloadClient.Timeout; got < 5*time.Minute {
		t.Errorf("a download has %s", got)
	}
}
