package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// The file holds the API key and the node token: a save leaves it private and
// whole, and keeps a symlinked config a symlink.
func TestSaveReplacesTheFilePrivately(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions and symlinks") //nolint:forbidigo // platform-specific: file modes
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("old: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link.yaml")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	cfg := Defaults()
	cfg.Provider.APIKey = "k"
	if err := Save(link, cfg); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", info.Mode().Perm())
	}
	if li, err := os.Lstat(link); err != nil || li.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the symlink was replaced (%v)", err)
	}
	if got, err := Load(path); err != nil || got.Provider.APIKey != "k" {
		t.Errorf("load: %v", err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Errorf("%d files left in the config folder, want 1", len(left))
	}
}
