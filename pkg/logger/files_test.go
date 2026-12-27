package logger

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setHome(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

func TestLogsGoToTheHomeFolderByDefault(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	l, err := New(DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	l.Info("hello")
	log, err := os.ReadFile(filepath.Join(home, ".local", "state", "flockadoo", "log", "flockadoo.log"))
	if err != nil || !strings.Contains(string(log), "hello") {
		t.Errorf("log %q, %v; want hello", log, err)
	}
}

// Without a home there is no default place: never a folder where the client
// happens to run.
func TestWithoutAHomeThereIsNoDefaultLogger(t *testing.T) {
	t.Chdir(t.TempDir())
	setHome(t, "")
	if l, err := New(DefaultConfig()); err == nil {
		_ = l.Close()
		t.Error("a logger was made without a place for its files")
	}
	if left, err := os.ReadDir("."); err != nil || len(left) != 0 {
		t.Errorf("left %v in the current folder, %v", left, err)
	}
}

// Close lets go of the files: they can be moved away, and what is logged next
// starts new ones.
func TestCloseReleasesTheLogFiles(t *testing.T) {
	dir := t.TempDir()
	l, err := New(&Config{LogDir: dir, MaxSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	l.Error("before")
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"flockadoo.log", "error.log"} {
		if err := os.Rename(filepath.Join(dir, name), filepath.Join(dir, "old-"+name)); err != nil {
			t.Fatal(err)
		}
	}
	l.Error("after")
	for _, name := range []string{"flockadoo.log", "error.log"} {
		log, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || !strings.Contains(string(log), "after") || strings.Contains(string(log), "before") {
			t.Errorf("%s = %q, %v; want only what was logged after Close", name, log, err)
		}
	}
}

// main closes whatever logger it has, also when it never installed one.
func TestALoggerWithoutFilesCloses(t *testing.T) {
	var none *Logger
	for name, l := range map[string]*Logger{"no logger": none, "the logger that discards": nop} {
		if err := l.Close(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
