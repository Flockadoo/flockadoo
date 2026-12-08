package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Under sudo, HOME is root's, where there is no config, so update asked the
// production default instead of the operator's server.
func TestUpdateConfigPathUnderSudo(t *testing.T) {
	root := filepath.Join(t.TempDir(), "root", ".config", "flockadoo", "config.yaml")
	userHome := t.TempDir()
	userCfg := filepath.Join(userHome, ".config", "flockadoo", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(userCfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userCfg, []byte("provider:\n  url: https://dev.example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lookup := func(name string) (string, error) {
		if name == "ubuntu" {
			return userHome, nil
		}
		return "", errors.New("no such user")
	}

	if got := updateConfigPath(root, "ubuntu", lookup); got != userCfg {
		t.Fatalf("sudo, root has no config: got %s, want %s", got, userCfg)
	}
	if got := updateConfigPath(root, "", lookup); got != root {
		t.Fatalf("no sudo: got %s", got)
	}
	if got := updateConfigPath(root, "nobody", lookup); got != root {
		t.Fatalf("unknown sudo user: got %s", got)
	}
	// Root's own config wins when there is one.
	if err := os.MkdirAll(filepath.Dir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root, []byte("provider: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := updateConfigPath(root, "ubuntu", lookup); got != root {
		t.Fatalf("root has a config: got %s", got)
	}
}

// A sudo user with no config leaves root's path alone.
func TestUpdateConfigPathSudoUserWithoutConfig(t *testing.T) {
	root := filepath.Join(t.TempDir(), "config.yaml")
	empty := t.TempDir()
	if got := updateConfigPath(root, "ubuntu", func(string) (string, error) { return empty, nil }); got != root {
		t.Fatalf("got %s", got)
	}
}
