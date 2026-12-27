package config

import (
	"os"
	"path/filepath"
	"testing"
)

// setHome points the user's home at dir on every platform; "" is no home.
func setHome(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

func TestTheDefaultPathsAreInTheUsersHome(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	if got, want := Defaults().Logging.LogDir, filepath.Join(home, ".local", "state", "flockadoo", "log"); got != want {
		t.Errorf("log folder %q, want %q", got, want)
	}
	if got, err := DefaultPath(); err != nil || got != filepath.Join(home, ".config", "flockadoo", "config.yaml") {
		t.Errorf("config path %q, %v", got, err)
	}
}

// Without a home there is no default place: never a path in the current folder.
func TestWithoutAHomeThereAreNoDefaultPaths(t *testing.T) {
	setHome(t, "")
	if got := Defaults().Logging.LogDir; got != "" {
		t.Errorf("log folder %q, want none", got)
	}
	if got, err := DefaultPath(); err == nil || got != "" {
		t.Errorf("config path %q, %v; want an error", got, err)
	}
}

// One is the smallest limit, and it is allowed.
func TestLimitsOfOneAreAccepted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("server:\n  max_concurrent_inference: 1\n  session_queue_limit: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if n, ok := cfg.ExplicitConcurrency(); n != 1 || !ok {
		t.Errorf("concurrency %d, %v; want 1, true", n, ok)
	}
	if cfg.Server.SessionQueueLimit != 1 {
		t.Errorf("session queue limit %d, want 1", cfg.Server.SessionQueueLimit)
	}
}

func TestNoConfigHasNoExplicitConcurrency(t *testing.T) {
	var none *Config
	if n, ok := none.ExplicitConcurrency(); n != 0 || ok {
		t.Errorf("no config: %d, %v; want 0, false", n, ok)
	}
	if n, ok := Defaults().ExplicitConcurrency(); n != 0 || ok {
		t.Errorf("defaults: %d, %v; want 0, false", n, ok)
	}
}

func TestAnEnrolledWorkerHasTheRoleAndANodeToken(t *testing.T) {
	var none *Config
	if none.EnrolledWorker() {
		t.Error("no config is an enrolled worker")
	}
	for _, tc := range []struct {
		role, token string
		want        bool
	}{
		{"worker", "token", true},
		{"worker", " ", false},
		{"master", "token", false},
		{"", "", false},
	} {
		cfg := Defaults()
		cfg.Provider.FlockRole, cfg.Provider.NodeToken = tc.role, tc.token
		if got := cfg.EnrolledWorker(); got != tc.want {
			t.Errorf("role %q, token %q: %v, want %v", tc.role, tc.token, got, tc.want)
		}
	}
}

func TestInDockerIsWhatTheImageSets(t *testing.T) {
	for value, want := range map[string]bool{"1": true, "": false, "0": false} {
		t.Setenv("FLOCKADOO_IN_DOCKER", value)
		if got := InDocker(); got != want {
			t.Errorf("FLOCKADOO_IN_DOCKER=%q: %v, want %v", value, got, want)
		}
	}
}
