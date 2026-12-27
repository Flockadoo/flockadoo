package main

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

// The config in the home folder wins, then one in the working folder. With
// neither, the home folder's path is where setup writes it.
func TestWhichConfigIsUsed(t *testing.T) {
	home := emptyHome(t)
	t.Chdir(t.TempDir())
	usual := filepath.Join(home, ".config", "flockadoo", "config.yaml")
	expect := func(when, want string) {
		t.Helper()
		if got, err := resolveConfigPath(); err != nil || got != want {
			t.Errorf("%s: %q, %v; want %q", when, got, err, want)
		}
	}
	expect("no config", usual)
	writeConfig(t, ".", "")
	expect("one in the working folder", "config.yaml")
	writeConfig(t, filepath.Dir(usual), "")
	expect("one in each", usual)
}

func TestLookupHome(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := lookupHome(me.Username); err != nil || got != me.HomeDir {
		t.Errorf("home of %s = %q, %v; want %q", me.Username, got, err, me.HomeDir)
	}
	if got, err := lookupHome("no-such-user-here"); err == nil || got != "" {
		t.Errorf("home of nobody = %q, %v; want an error", got, err)
	}
}

// Without a usable key the client does not start, and without a terminal it
// says how to set one up. A flock worker's node token is enough.
func TestWhichConfigNeedsSetup(t *testing.T) {
	emptyHome(t)
	const setupHint = "Run: flockadoo setup"
	for name, tc := range map[string]struct{ body, err string }{
		"a key":                   {"provider:\n  api_key: k\n", ""},
		"an enrolled worker":      {"provider:\n  flock_role: worker\n  node_token: n\n", ""},
		"no key":                  {"provider:\n  model: m\n", setupHint},
		"a worker not enrolled":   {"provider:\n  flock_role: worker\n", setupHint},
		"a file that is not YAML": {"provider: [", "failed to parse configuration file"},
	} {
		err := maybeFirstRunSetup(writeConfig(t, t.TempDir(), tc.body))
		if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s: error %v, want %q", name, err, tc.err)
		}
	}
	missing := filepath.Join(t.TempDir(), "config.yaml")
	if err := maybeFirstRunSetup(missing); err == nil || !strings.Contains(err.Error(), setupHint) {
		t.Errorf("no file: error %v, want %q", err, setupHint)
	}
	// A path through a file can hold no config, and setup could not write one.
	if err := maybeFirstRunSetup(filepath.Join(writeConfig(t, t.TempDir(), ""), "config.yaml")); err == nil {
		t.Error("a path through a file was accepted")
	}
}

// `flockadoo benchmark` leaves the mark the running client looks for, next to
// the config it is given, else next to the one in the home folder.
func TestBenchmarkAsksTheRunningClient(t *testing.T) {
	home := emptyHome(t)
	t.Chdir(t.TempDir())
	usual := filepath.Join(home, ".config", "flockadoo")
	writeConfig(t, usual, "")
	given := writeConfig(t, t.TempDir(), "")
	marked := func(dir string) bool {
		_, err := os.Stat(filepath.Join(dir, "benchmark.force"))
		return err == nil
	}
	for _, tc := range []struct {
		args         []string
		given, usual bool
	}{
		{[]string{"--config", given}, true, false},
		{nil, true, true},
	} {
		var err error
		stdout, _ := output(t, func() { err = runBenchmark(tc.args) })
		if err != nil || !strings.HasPrefix(stdout, "benchmark requested") {
			t.Errorf("benchmark %v: %v, printed %q", tc.args, err, stdout)
		}
		if marked(filepath.Dir(given)) != tc.given || marked(usual) != tc.usual {
			t.Errorf("benchmark %v: marked %v and %v, want %v and %v", tc.args, marked(filepath.Dir(given)), marked(usual), tc.given, tc.usual)
		}
	}
	for _, args := range [][]string{{"--no-such-flag"}, {"--config", filepath.Join(t.TempDir(), "missing", "config.yaml")}} {
		if stdout, _ := output(t, func() {
			if err := runBenchmark(args); err == nil {
				t.Errorf("benchmark %v did not fail", args)
			}
		}); stdout != "" {
			t.Errorf("benchmark %v said %q", args, stdout)
		}
	}
}
