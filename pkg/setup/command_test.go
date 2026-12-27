package setup

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/engine"
)

// `flockadoo setup` takes its flags from the command line and its streams from
// the process, so these run it with the process's output going to files.

// runSetup runs Run with args and returns what it wrote to stdout and stderr.
func runSetup(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	dir := t.TempDir()
	open := func(name string) *os.File {
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	oldIn, oldOut, oldErr := os.Stdin, os.Stdout, os.Stderr
	in, out, errOut := open("in"), open("out"), open("err")
	os.Stdin, os.Stdout, os.Stderr = in, out, errOut
	defer func() {
		os.Stdin, os.Stdout, os.Stderr = oldIn, oldOut, oldErr
		for _, f := range []*os.File{in, out, errOut} {
			_ = f.Close()
		}
	}()
	err = Run(args)
	read := func(name string) string {
		b, readErr := os.ReadFile(filepath.Join(dir, name))
		if readErr != nil {
			t.Fatal(readErr)
		}
		return string(b)
	}
	return read("out"), read("err"), err
}

// noEngine makes every engine look missing, and an install a failure.
func noEngine(t *testing.T) {
	t.Helper()
	singlePlan(t)
	detectEngine = func(kind engine.Kind) engine.Detected { return engine.Detected{Kind: kind} }
	installEngine = func(_ context.Context, _ engine.Kind, _ string, _ io.Writer) error {
		t.Error("setup installed an engine")
		return nil
	}
}

func setupArgs(cfgPath string, more ...string) []string {
	return append([]string{
		"--config", cfgPath, "--model", "Qwen/Qwen3-0.6B", "--api-key", "k",
		"--offline-catalog", filepath.Join("testdata", "catalog.json"), "--yes", "--no-start",
	}, more...)
}

func TestSetupHelpIsShownAndNothingRuns(t *testing.T) {
	noEngine(t)
	for _, args := range [][]string{{"--help"}, {"help"}, {"--", "--help"}} {
		stdout, stderr, err := runSetup(t, args...)
		if err != nil || !strings.Contains(stderr, "flockadoo setup [flags]") || stdout != "" {
			t.Errorf("setup %v = %v, stdout %q, stderr %q; want only the help", args, err, stdout, stderr)
		}
	}
}

func TestSetupRefusesWhatItDoesNotKnow(t *testing.T) {
	noEngine(t)
	for arg, want := range map[string]string{"--bogus": "bogus", "extra": "unexpected argument: extra"} {
		stdout, _, err := runSetup(t, arg)
		if err == nil || !strings.Contains(err.Error(), want) || stdout != "" {
			t.Errorf("setup %s = %v, stdout %q; want an error naming %q and nothing run", arg, err, stdout, want)
		}
	}
}

// PROVIDER_TYPE is the default engine; --engine wins over it.
func TestSetupTakesTheEngineFromTheFlagThenTheEnvironment(t *testing.T) {
	noEngine(t)
	vllm := string(engine.RuntimeKind(runtime.GOOS, engine.KindVLLM))
	for _, tc := range []struct {
		name, env string
		args      []string
		want      string
	}{
		{"the environment", "llama_cpp", nil, "llama_cpp"},
		{"the flag over the environment", "llama_cpp", []string{"--engine", "vllm"}, vllm},
		{"the flag alone", "", []string{"--engine", "vllm"}, vllm},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PROVIDER_TYPE", tc.env)
			cfgPath := filepath.Join(t.TempDir(), "config.yaml")
			stdout, stderr, err := runSetup(t, setupArgs(cfgPath, tc.args...)...)
			if err != nil {
				t.Fatalf("setup: %v\n%s", err, stderr)
			}
			if !strings.Contains(stdout, "flockadoo --config "+cfgPath) {
				t.Errorf("setup does not say how to start the client:\n%s", stdout)
			}
			cfg, err := config.Load(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Provider.Engine != tc.want {
				t.Errorf("engine %q, want %q", cfg.Provider.Engine, tc.want)
			}
		})
	}
}
