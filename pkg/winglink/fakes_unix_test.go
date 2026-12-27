//go:build !windows

package winglink

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// fakeSudo is the only command on PATH: a script that writes down its arguments and gains no rights.
type fakeSudo struct {
	t   *testing.T
	dir string // the PATH
	log string
}

// newFakeSudo gives the test an empty HOME and a PATH with nothing on it but the fake.
// body is what the script does after it wrote its arguments down.
func newFakeSudo(t *testing.T, body string) *fakeSudo {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root runs these commands itself, without sudo") //nolint:forbidigo // as root the package would act on the real machine
	}
	t.Setenv("HOME", t.TempDir())
	f := &fakeSudo{t: t, dir: t.TempDir()}
	f.log = filepath.Join(f.dir, "calls")
	script(t, filepath.Join(f.dir, "sudo"), `printf '%s\n' "$*" >> '`+f.log+"'\n"+body)
	t.Setenv("PATH", f.dir)
	// Nothing a test does may fetch a release.
	old := downloadClient
	t.Cleanup(func() { downloadClient = old })
	downloadClient = &http.Client{Transport: noNetwork{}}
	return f
}

// refuseAfter is a sudo that says yes n times and then no.
func refuseAfter(t *testing.T, n int) *fakeSudo {
	return newFakeSudo(t, `i=0; while read -r _; do i=$((i+1)); done < "${0%/*}/calls"; [ $i -le `+strconv.Itoa(n)+` ]`)
}

func (f *fakeSudo) calls() string {
	f.t.Helper()
	b, err := os.ReadFile(f.log)
	if err != nil && !os.IsNotExist(err) {
		f.t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

type noNetwork struct{}

func (noNetwork) RoundTrip(*http.Request) (*http.Response, error) { return nil, io.ErrClosedPipe }

func script(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
}

// fakeCLI is a winglink that answers `status` and `ip` with these shell commands.
func fakeCLI(t *testing.T, status, ip string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "winglink")
	script(t, path, "PATH=/usr/bin:/bin\ncase \"$*\" in\n'status --json') "+status+" ;;\n'ip -4') "+ip+" ;;\n*) exit 64 ;;\nesac")
	return path
}

// systemBinary is a harmless program that belongs to root, in directories only root can write.
func systemBinary(t *testing.T) string {
	t.Helper()
	path, err := filepath.EvalSymlinks("/usr/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	if st.Uid != 0 {
		t.Skip("no file of root's to test with") //nolint:forbidigo // in a rootless sandbox root's files show as nobody's
	}
	return path
}
