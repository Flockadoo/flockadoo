//go:build !windows

package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An engine installed in a virtual environment (the client's own ~/.venv-vllm)
// is run by its full path, not activated, so the tools installed beside it
// were not on its PATH. vLLM 0.35 on two GPUs runs ninja, installed in the
// venv, to compile FlashInfer's all-reduce, and failed with "No such file or
// directory: 'ninja'" (the first rented two-GPU run, 2026-12-16). The engine is
// now started with its venv's bin directory first on PATH, as activating the
// venv would put it; any other engine keeps the PATH it had.

// venvTool is a tool that exists only in the test's venv, so a ninja installed
// on the machine running the tests cannot make the test pass.
const venvTool = "flockadoo-venv-only-tool"

// fakeEngine writes an engine script into dir/bin that prints its PATH and
// FLOCKADOO_TEST_EXTRA and then runs venvTool by name; venv makes dir a
// virtual environment (pyvenv.cfg) with venvTool beside the engine.
func fakeEngine(t *testing.T, dir string, venv bool) string {
	t.Helper()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	engine := filepath.Join(bin, "vllm")
	script := "#!/bin/sh\necho \"PATH=$PATH\"\necho \"EXTRA=$FLOCKADOO_TEST_EXTRA\"\n" + venvTool + " && echo TOOL-RAN\n"
	if err := os.WriteFile(engine, []byte(script), 0o755); err != nil { //nolint:gosec // a test engine script must be executable
		t.Fatal(err)
	}
	if venv {
		if err := os.WriteFile(filepath.Join(dir, "pyvenv.cfg"), []byte("home = /usr/bin\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bin, venvTool), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil { //nolint:gosec // a test tool must be executable
			t.Fatal(err)
		}
	}
	return engine
}

// startAndRead starts spec and returns its log once it has exited.
func startAndRead(t *testing.T, spec Spec) string {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "engine.log")
	exited, err := StartDetached(spec, logPath)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	case <-time.After(20 * time.Second):
		t.Fatal("the test engine did not exit")
	}
	out, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestAnEngineInAVenvFindsTheToolsBesideIt(t *testing.T) {
	venv := t.TempDir()
	engine := fakeEngine(t, venv, true)
	for _, extra := range [][]string{nil, {"FLOCKADOO_TEST_EXTRA=kept"}} {
		out := startAndRead(t, Spec{Bin: engine, Env: extra})
		if !strings.Contains(out, "TOOL-RAN") {
			t.Errorf("env %v: the engine could not run a tool in its venv:\n%s", extra, out)
		}
		if want := "PATH=" + filepath.Join(venv, "bin") + string(os.PathListSeparator); !strings.Contains(out, want) {
			t.Errorf("env %v: the venv's bin is not first on the engine's PATH:\n%s", extra, out)
		}
		if extra != nil && !strings.Contains(out, "EXTRA=kept") {
			t.Errorf("the engine lost its own environment (%v):\n%s", extra, out)
		}
	}
}

func TestAnEngineOutsideAVenvKeepsItsPath(t *testing.T) {
	dir := t.TempDir()
	engine := fakeEngine(t, dir, false) // no pyvenv.cfg: not a venv
	path, _ := os.LookupEnv("PATH")
	out := startAndRead(t, Spec{Bin: engine})
	if !strings.Contains(out, "PATH="+path+"\n") {
		t.Errorf("an engine outside a venv got another PATH:\n%s", out)
	}
	if strings.Contains(out, "TOOL-RAN") {
		t.Errorf("an engine outside a venv ran a tool it should not find:\n%s", out)
	}
}

// The PATH entry is replaced in place, whatever its case (Windows spells it
// Path), and added when the environment has none.
func TestThePathIsPrefixedOnce(t *testing.T) {
	sep := string(os.PathListSeparator)
	for _, c := range []struct {
		env  []string
		want []string
	}{
		{[]string{"A=1", "PATH=/usr/bin", "B=2"}, []string{"A=1", "PATH=/venv/bin" + sep + "/usr/bin", "B=2"}},
		{[]string{"Path=C:\\Windows"}, []string{"Path=/venv/bin" + sep + "C:\\Windows"}},
		{[]string{"A=1"}, []string{"A=1", "PATH=/venv/bin"}},
	} {
		got := pathFirst(c.env, "/venv/bin")
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("pathFirst(%v) = %v, want %v", c.env, got, c.want)
		}
	}
}
