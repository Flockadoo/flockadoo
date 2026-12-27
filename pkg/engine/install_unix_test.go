//go:build !windows

package engine

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

// The vLLM install runs uv, then the venv's own vllm and python. Here each is
// a script that writes down how it was called, so nothing is installed.

// vllmWorld is a machine with a fake uv on the PATH and, with nvidia, a fake
// nvidia-smi. help is what the installed vllm prints for -h. A command whose
// line contains fail exits 1. calls reads the commands run so far.
func vllmWorld(t *testing.T, nvidia bool, help, fail string) (venv string, calls func() []string) {
	t.Helper()
	home, onPath := emptyMachine(t)
	t.Setenv("TEST_HELP", help)
	t.Setenv("TEST_FAIL", fail)
	record := "#!/bin/sh\nline=\"${0##*/} $*\"\necho \"$line\" >> \"$HOME/calls\"\n" +
		"if [ -n \"$TEST_FAIL\" ]; then case \"$line\" in *\"$TEST_FAIL\"*) exit 1;; esac; fi\n"
	tool := program(t, filepath.Join(home, "tool"), record+"if [ \"$1\" = -h ]; then echo \"$TEST_HELP\"; fi\n")
	program(t, filepath.Join(onPath, "uv"), record+
		"if [ \"$1\" = venv ]; then for venv; do :; done; /bin/mkdir -p \"$venv/bin\" && /bin/cp '"+tool+"' \"$venv/bin/python\" && /bin/cp '"+tool+"' \"$venv/bin/vllm\"; fi\n")
	if nvidia {
		program(t, filepath.Join(onPath, "nvidia-smi"), "#!/bin/sh\n")
	}
	return filepath.Join(home, ".venv-vllm"), func() []string {
		out, _ := os.ReadFile(filepath.Join(home, "calls"))
		return strings.Split(strings.TrimSpace(string(out)), "\n")
	}
}

const (
	kernelsHelp = "{chat,serve,download-kernels}" // a vLLM that downloads its own kernels
	olderHelp   = "{chat,serve}"
	cudaCheck   = "python -c import torch; torch.cuda.init()"
)

func TestTheVLLMInstallRunsEachStep(t *testing.T) {
	for name, tc := range map[string]struct {
		nvidia        bool
		help, version string
		requirement   string
		after         []string
	}{
		"with its own kernel download": {true, kernelsHelp, "0.31.0", "vllm==0.31.0", []string{"vllm -h", "vllm download-kernels", cudaCheck}},
		"with FlashInfer's":            {true, olderHelp, "", "vllm", []string{"vllm -h", "python -m flashinfer download-kernels", cudaCheck}},
		"without an NVIDIA driver":     {false, kernelsHelp, "", "vllm", nil},
	} {
		t.Run(name, func(t *testing.T) {
			venv, calls := vllmWorld(t, tc.nvidia, tc.help, "")
			program(t, filepath.Join(venv, "old"), "")
			var out bytes.Buffer
			if err := Install(t.Context(), KindVLLM, tc.version, &out); err != nil {
				t.Fatal(err)
			}
			want := append([]string{
				"uv venv --python 3.12 --managed-python --seed --clear " + venv,
				"uv pip install --python " + venv + "/bin/python " + tc.requirement,
			}, tc.after...)
			if got := calls(); !slices.Equal(got, want) {
				t.Errorf("ran\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			// A pinned release starts from no venv; otherwise uv --clear replaces it.
			if _, err := os.Stat(filepath.Join(venv, "old")); os.IsNotExist(err) != (tc.version != "") {
				t.Errorf("version %q: the old venv's file: %v", tc.version, err)
			}
			if skipped := strings.Contains(out.String(), "nvidia-smi not found"); skipped == tc.nvidia {
				t.Errorf("nvidia %v: the output says %q", tc.nvidia, out.String())
			}
		})
	}
}

// A step that fails fails the install, and no later step runs.
func TestAFailedVLLMStepFailsTheInstall(t *testing.T) {
	for _, tc := range []struct {
		fail, help string
		steps      int
	}{
		{"uv venv", kernelsHelp, 1},
		{"uv pip", kernelsHelp, 2},
		{"vllm download-kernels", kernelsHelp, 4},
		{"flashinfer", olderHelp, 4},
		{"torch", kernelsHelp, 5},
	} {
		_, calls := vllmWorld(t, true, tc.help, tc.fail)
		if err := Install(t.Context(), KindVLLM, "", io.Discard); err == nil {
			t.Errorf("%s failed and the install did not", tc.fail)
		}
		if got := calls(); len(got) != tc.steps || !strings.Contains(got[len(got)-1], tc.fail) {
			t.Errorf("%s failed; ran %q, want it to be the last of %d", tc.fail, got, tc.steps)
		}
	}
}

func TestAnInstallWithoutAHomeIsRefused(t *testing.T) {
	_, calls := vllmWorld(t, true, kernelsHelp, "")
	uv, err := EnsureUV(t.Context(), io.Discard)
	if err != nil || filepath.Base(uv) != "uv" {
		t.Errorf("EnsureUV = %q, %v; want the uv on the PATH", uv, err)
	}
	home, _ := os.UserHomeDir()
	t.Setenv("HOME", "")
	if err := Install(t.Context(), KindVLLM, "", io.Discard); err == nil {
		t.Error("vLLM was installed without a home")
	}
	if uv, err := EnsureUV(t.Context(), io.Discard); err == nil {
		t.Errorf("EnsureUV = %q without a home, want an error", uv)
	}
	t.Setenv("HOME", home)
	if got := calls(); !slices.Equal(got, []string{""}) {
		t.Errorf("ran %q", got)
	}
}

// A venv that cannot be removed, or a uv that cannot be installed, stops the
// install before it runs anything.
func TestAVLLMInstallThatCannotStartRunsNothing(t *testing.T) {
	venv, calls := vllmWorld(t, true, kernelsHelp, "")
	home := filepath.Dir(venv)
	// A symlink to itself: os.Stat fails for another reason than "not there".
	if err := os.Symlink(venv, venv); err != nil {
		t.Fatal(err)
	}
	if err := Install(t.Context(), KindVLLM, "0.31.0", io.Discard); err == nil {
		t.Error("the unreadable venv was ignored")
	}
	if got := calls(); !slices.Equal(got, []string{""}) {
		t.Errorf("unreadable venv: ran %q", got)
	}

	noDownloads(t)
	t.Setenv("PATH", t.TempDir()) // no uv
	if err := Install(t.Context(), KindVLLM, "", io.Discard); err == nil || !strings.Contains(err.Error(), "uv") {
		t.Errorf("Install without uv = %v, want uv's error", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "bin", "uv")); err == nil {
		t.Error("a uv was installed")
	}
}

var errNoDownloads = errors.New("test: no downloads")

type refuseAll struct{ asked *[]string }

func (r refuseAll) RoundTrip(req *http.Request) (*http.Response, error) {
	*r.asked = append(*r.asked, req.URL.String())
	return nil, errNoDownloads
}

// noDownloads makes every engine download fail, and returns the URLs asked for.
func noDownloads(t *testing.T) *[]string {
	t.Helper()
	asked, old := new([]string), downloadClient
	downloadClient = &http.Client{Transport: refuseAll{asked}}
	t.Cleanup(func() { downloadClient = old })
	return asked
}

// The installers may be given nowhere to write.
func TestInstallWritesOnlyWhereItIsTold(t *testing.T) {
	metalWorld(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "echo from the script\n") })
	if err := Install(t.Context(), KindVLLMMetal, "", nil); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Install(t.Context(), KindVLLMMetal, "", &out); err != nil || !strings.Contains(out.String(), "from the script") {
		t.Errorf("Install wrote %q, %v; want the installer's output", out.String(), err)
	}
}

// Half an install script must never run: the connection was cut.
func TestACutOffMetalInstallerIsNotRun(t *testing.T) {
	noScripts(t)
	venv := metalWorld(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = io.WriteString(w, "echo half\n")
	})
	if err := installVLLMMetal(t.Context(), io.Discard); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("installVLLMMetal = %v, want the cut-off download", err)
	}
	if _, err := os.Stat(venv); err != nil {
		t.Errorf("the working engine was removed: %v", err)
	}
}

// Names that are not a file in the install folder are passed over.
func TestArchiveNamesThatAreNotFilesAreSkipped(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "dest")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", ".", ".."} {
		if err := writeArchiveLink(dir, name, "lib.so"); err != nil {
			t.Errorf("link %q: %v", name, err)
		}
		err := writeArchiveFile(dir, name, 0o644, func() (io.ReadCloser, error) {
			t.Errorf("file %q was read", name)
			return nil, errors.New("not read")
		})
		if err != nil {
			t.Errorf("file %q: %v", name, err)
		}
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		t.Errorf("the install folder is now %v, %v", st, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("the folder holds %v", entries)
	}
}

func TestAnArchiveLinkReplacesTheOldOneAndStaysInside(t *testing.T) {
	dir := t.TempDir()
	for _, target := range []string{"lib.so.1", "lib.so.2"} {
		if err := writeArchiveLink(dir, "lib.so", target); err != nil {
			t.Fatal(err)
		}
		if got, err := os.Readlink(filepath.Join(dir, "lib.so")); err != nil || got != target {
			t.Errorf("lib.so -> %q, %v; want %s", got, err, target)
		}
	}
	for _, target := range []string{"", ".", "..", "/lib.so", "sub/lib.so", `sub\lib.so`} {
		err := writeArchiveLink(dir, "bad.so", target)
		if err == nil || !strings.Contains(err.Error(), "outside the install folder") {
			t.Errorf("link to %q: %v, want it refused", target, err)
		}
		if _, err := os.Lstat(filepath.Join(dir, "bad.so")); err == nil {
			t.Fatalf("link to %q was made", target)
		}
	}
}

// A file that could not be copied whole is an error, though it closed well.
func TestAFileThatCannotBeUnpackedIsAnError(t *testing.T) {
	broken := errors.New("broken archive")
	err := writeArchiveFile(t.TempDir(), "llama-server", 0o755, func() (io.ReadCloser, error) {
		return io.NopCloser(iotest.ErrReader(broken)), nil
	})
	if !errors.Is(err, broken) {
		t.Errorf("writeArchiveFile = %v, want %v", err, broken)
	}
}

// An archive's files can be run: a mode without an execute bit gets one.
func TestUnpackedFilesAreExecutable(t *testing.T) {
	for mode, want := range map[os.FileMode]os.FileMode{0o644: 0o755, 0o700: 0o700, 0o555: 0o555} {
		if got := modeOrExec(mode); got != want {
			t.Errorf("modeOrExec(%o) = %o, want %o", mode, got, want)
		}
	}
}
