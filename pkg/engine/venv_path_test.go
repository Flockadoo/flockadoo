package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The PATH entry the engine uses is changed in place, whatever its case
// (Windows spells it Path), and added when the environment has none. os/exec
// keeps the last of a repeated key, so a PATH in engine_env or the server's
// flock environment, appended after the client's own, is the one prefixed
// (review of the venv PATH fix).
func TestThePathTheEngineUsesIsPrefixed(t *testing.T) {
	sep := string(os.PathListSeparator)
	for _, c := range []struct {
		env  []string
		want []string
	}{
		{[]string{"A=1", "PATH=/usr/bin", "B=2"}, []string{"A=1", "PATH=/venv/bin" + sep + "/usr/bin", "B=2"}},
		{[]string{"Path=C:\\Windows"}, []string{"Path=/venv/bin" + sep + "C:\\Windows"}},
		{[]string{"A=1"}, []string{"A=1", "PATH=/venv/bin"}},
		{[]string{"PATH=/usr/bin", "PATH=/usr/local/cuda/bin"}, []string{"PATH=/usr/bin", "PATH=/venv/bin" + sep + "/usr/local/cuda/bin"}},
		{[]string{"=C:=C:\\", "PATH=/a"}, []string{"=C:=C:\\", "PATH=/venv/bin" + sep + "/a"}},
	} {
		got := pathFirst(c.env, "/venv/bin")
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("pathFirst(%v) = %v, want %v", c.env, got, c.want)
		}
	}
}

// A venv is found from its marker one level above the engine's directory, in
// the Unix (bin) and Windows (Scripts) layouts; a relative name or a binary
// outside a venv is not one.
func TestAVenvIsFoundFromItsMarker(t *testing.T) {
	venv, plain := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(venv, "pyvenv.cfg"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for bin, want := range map[string]string{
		filepath.Join(venv, "bin", "vllm"):         filepath.Join(venv, "bin"),
		filepath.Join(venv, "Scripts", "vllm.exe"): filepath.Join(venv, "Scripts"),
		filepath.Join(plain, "bin", "vllm"):        "",
		"vllm":                                     "",
	} {
		if got := venvBin(bin); got != want {
			t.Errorf("venvBin(%q) = %q, want %q", bin, got, want)
		}
	}
}
