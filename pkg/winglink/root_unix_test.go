//go:build !windows

package winglink

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestRootOwnedRejectsUserFileAndSymlink(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "winglink")
	if err := os.WriteFile(path, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		if err := rootOwned(path); err == nil {
			t.Fatal("user-owned file accepted")
		}
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if err := rootOwned(link); err == nil {
		t.Fatal("symlink accepted")
	}
	if err := ancestorsLocked(dir); err == nil {
		t.Fatal("user-writable directory accepted")
	}
}

func refused(t *testing.T, what string, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("%s: %v, want an error with %q", what, err, want)
	}
}

// Each refusal says what is wrong with the file, and root's own program passes.
func TestWhyAFileIsNotTrusted(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("everything root makes belongs to root") //nolint:forbidigo // the refusals are about another user's files
	}
	dir := t.TempDir()
	file, link := filepath.Join(dir, "file"), filepath.Join(dir, "link")
	script(t, file, "")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	refused(t, "a link", rootOwned(link), "link is a symlink")
	refused(t, "a directory", rootOwned(dir), "is not a regular file")
	refused(t, "the user's file", rootOwned(file), "is not owned by root")
	refused(t, "a file as a directory", ancestorsLocked(file), "is not a directory")
	refused(t, "a link as a directory", ancestorsLocked(link), "link is a symlink")
	refused(t, "the user's directory", ancestorsLocked(dir), "is writable by this user")
	refused(t, "a link to install over", rejectSymlink(link), "link is a symlink")
	for _, path := range []string{file, filepath.Join(dir, "missing")} {
		if err := rejectSymlink(path); err != nil {
			t.Errorf("install over %s: %v", path, err)
		}
	}
	refused(t, "a path through a file", rejectSymlink(filepath.Join(file, "x")), "not a directory")
	if err := rootOwned(systemBinary(t)); err != nil {
		t.Errorf("root's program: %v", err)
	}
	if runtime.GOOS == "linux" { // root's file, below the link /proc/self
		refused(t, "root's file below a link", rootOwned("/proc/self/net/dev"), "/proc/self is a symlink")
	}
}

// Who can write a directory: its owner, a member of its group, or everyone, each only with the mode bit for it.
func TestWhoCanWriteADirectory(t *testing.T) {
	uid, gid := uint32(os.Geteuid()), uint32(os.Getegid())
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	foreign := uint32(54321)
	for foreign == gid || slices.Contains(groups, int(foreign)) {
		foreign++
	}
	for _, c := range []struct {
		name     string
		uid, gid uint32
		mode     uint32
		want     bool
	}{
		{"mine", uid, foreign, 0o755, true},
		{"mine, read-only", uid, foreign, 0o555, false},
		{"another's", uid + 1, foreign, 0o755, false},
		{"my group's", uid + 1, gid, 0o775, true},
		{"my group's, read-only", uid + 1, gid, 0o755, false},
		{"another group's", uid + 1, foreign, 0o775, false},
		{"everyone's", uid + 1, foreign, 0o757, true},
	} {
		var st unix.Stat_t
		st.Uid, st.Gid = c.uid, c.gid
		for bit := range 9 { // Mode has another type on macOS
			if c.mode&(1<<bit) != 0 {
				st.Mode |= 1 << bit
			}
		}
		if got := userWritable(st); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// The password is asked for only when sudo does not have it already.
func TestSudoAsksForThePasswordOnce(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct{ name, body, calls, fails string }{
		{"already allowed", "", "-n true", ""},
		{"password taken", `[ "$1" = -v ]`, "-n true\n-v", ""},
		{"password refused", "exit 1", "-n true\n-v", "sudo: exit status 1"},
	} {
		sudo := newFakeSudo(t, c.body)
		got := ""
		if err := ensureSudo(ctx, "test"); err != nil {
			got = err.Error()
		}
		if got != c.fails || sudo.calls() != c.calls {
			t.Errorf("%s: %q after %q, want %q after %q", c.name, got, sudo.calls(), c.fails, c.calls)
		}
	}
	t.Setenv("PATH", t.TempDir())
	refused(t, "no sudo", ensureSudo(ctx, "test this"), "winglink needs root to test this, and sudo is not installed")
}

// The directory of the binaries is made by root, and is refused if this user could still write there.
func TestTheInstallDirectoryIsLockedDown(t *testing.T) {
	ctx := context.Background()
	sudo := newFakeSudo(t, "")
	dir := filepath.Join(t.TempDir(), "libexec")
	link := dir + "-link"
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	refused(t, "a link", lockDownDir(ctx, link), "is a symlink")
	if got := sudo.calls(); got != "" {
		t.Errorf("a link: ran sudo %q", got)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	refused(t, "still the user's", lockDownDir(ctx, dir), "is writable by this user")
	if got, want := sudo.calls(), "-n -- install -d -o root -g root -m 0755 "+dir; got != want {
		t.Errorf("ran sudo %q, want %q", got, want)
	}
	newFakeSudo(t, "exit 1")
	refused(t, "sudo fails", lockDownDir(ctx, dir), "sudo install: exit status 1")
}

// A command or a daemon is run as root only if root owns it.
func TestOnlyRootsProgramsRunAsRoot(t *testing.T) {
	ctx := context.Background()
	program := systemBinary(t)
	sudo := newFakeSudo(t, "echo said; echo failed >&2")
	mine := filepath.Join(t.TempDir(), "winglinkd")
	script(t, mine, "")
	_, err := commandAsRoot(ctx, mine, "up")
	refused(t, "the user's command", err, "refusing to run "+mine+" as root")
	refused(t, "the user's daemon", startDaemon(ctx, mine), "refusing to run "+mine+" as root")
	if got := sudo.calls(); got != "" {
		t.Errorf("ran sudo %q", got)
	}

	cmd, err := commandAsRoot(ctx, program, "up", "--auth-key", "file:x")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"sudo", "-n", "--", program, "up", "--auth-key", "file:x"}; !slices.Equal(cmd.Args, want) {
		t.Errorf("command %q, want %q", cmd.Args, want)
	}
	if err := startDaemon(ctx, program); err != nil {
		t.Fatal(err)
	}
	if got, want := sudo.calls(), "-n -b -- "+program; got != want {
		t.Errorf("started the daemon with %q, want %q", got, want)
	}
	if got := tailFile(daemonLogPath(), 800); got != "said\nfailed" {
		t.Errorf("the daemon's log has %q", got)
	}
}

// What root is to write goes through sudo tee, and a failure says why.
func TestAFileIsWrittenAsRoot(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "winglink.tmp")
	sudo := newFakeSudo(t, `shift 2; PATH=/usr/bin:/bin exec "$@"`)
	if err := writeAsRoot(ctx, strings.NewReader("the binary"), path); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "the binary" {
		t.Errorf("wrote %q, %v", got, err)
	}
	if got, want := sudo.calls(), "-n -- tee "+path; got != want {
		t.Errorf("ran sudo %q, want %q", got, want)
	}
	newFakeSudo(t, "echo ' a password is required ' >&2; exit 1")
	refused(t, "no password", writeAsRoot(ctx, strings.NewReader("x"), path), "sudo tee "+path+": exit status 1: a password is required")
}
