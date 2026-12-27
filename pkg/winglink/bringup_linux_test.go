package winglink

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// BringUp is run here without its two steps that touch the machine, the install and the start of the daemon:
// it never learns of a winglink binary, so it cannot run one, and the only command it can find is the fake sudo.

// pinned replaces the pinned release, so that a Winglink installed on this machine is not the pinned one.
func pinned(t *testing.T, release string) {
	t.Helper()
	old := releaseJSON
	t.Cleanup(func() { releaseJSON = old })
	releaseJSON = []byte(release)
}

func pinFor(t *testing.T, names ...string) string {
	t.Helper()
	p := Pin{Version: "v0", SHA256: map[string]string{}}
	for _, name := range names {
		p.SHA256[name] = strings.Repeat("a", 64)
	}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// steps replaces the slow steps. It returns what BringUp announced; the step named failing fails.
func steps(t *testing.T, failing string) *[]string {
	t.Helper()
	var seen []string
	old := WithWait
	t.Cleanup(func() { WithWait = old })
	WithWait = func(msg string, _ func() error) error {
		seen = append(seen, msg)
		if msg == failing {
			return errors.New(msg + " failed")
		}
		return nil
	}
	return &seen
}

// refuseAfter is a sudo that says yes n times and then no.
func refuseAfter(t *testing.T, n int) *fakeSudo {
	return newFakeSudo(t, `i=0; while read -r _; do i=$((i+1)); done < "${0%/*}/calls"; [ $i -le `+strconv.Itoa(n)+` ]`)
}

func TestWhereBringUpStops(t *testing.T) {
	cli, daemon, err := hostAsset()
	if err != nil {
		t.Fatal(err)
	}
	const download, start = "Downloading winglink", "Starting winglink"
	for _, c := range []struct {
		name        string
		login, key  string
		sudoAllowed int // how often sudo says yes
		failing     string
		want        string
		steps       string
	}{
		{"the password is asked before the download", "", "", 0, "", "sudo: ", ""},
		{"the download fails", "", "", 9, download, download + " failed", download},
		{"the password is asked before the start", "", "", 1, "", "sudo: ", download},
		{"the start fails", "", "", 9, start, start + " failed", download + ", " + start},
		{"nothing to join with", "", "", 9, "", "winglink is not connected and the one-shot key was already used", download + ", " + start},
		{"joining needs root", "https://wl.example", "", 2, "", "sudo: ", download + ", " + start},
		{"joining again without a key", "https://wl.example", "", 9, "", "refusing to run  as root", download + ", " + start},
		{"leaving the old flock needs root", "https://wl.example", "one-shot", 2, "", "sudo: ", download + ", " + start},
		{"a new key leaves the old flock first", "https://wl.example", "one-shot", 9, "", "refusing to run  as root", download + ", " + start},
	} {
		t.Run(c.name, func(t *testing.T) {
			refuseAfter(t, c.sudoAllowed)
			pinned(t, pinFor(t, cli, daemon))
			seen := steps(t, c.failing)
			ip, id, err := BringUp(context.Background(), c.login, c.key)
			refused(t, "bring-up", err, c.want)
			if ip != "" || id != "" {
				t.Errorf("address %q, node %q", ip, id)
			}
			if got := strings.Join(*seen, ", "); got != c.steps {
				t.Errorf("steps %q, want %q", got, c.steps)
			}
			if got := loadAuthKey(); got != c.key {
				t.Errorf("the key kept for the next try is %q, want %q", got, c.key)
			}
		})
	}
}

// Nothing is asked or fetched when the key cannot be kept, or the release is not known.
func TestBringUpStopsBeforeItAsksForAnything(t *testing.T) {
	for _, c := range []struct{ name, home, release, want string }{
		{"no home for the key", "", pinFor(t), "$HOME is not defined"},
		{"a release file that is no JSON", t.TempDir(), "{", "release.json: "},
	} {
		sudo := newFakeSudo(t, "")
		t.Setenv("HOME", c.home)
		pinned(t, c.release)
		seen := steps(t, "")
		_, _, err := BringUp(context.Background(), "https://wl.example", "one-shot")
		refused(t, c.name, err, c.want)
		if len(*seen) != 0 || sudo.calls() != "" {
			t.Errorf("%s: steps %q, sudo %q", c.name, *seen, sudo.calls())
		}
	}
}

// Nothing is installed without a pinned hash for both files, or without root.
func TestWhatStopsTheInstall(t *testing.T) {
	cli, daemon, err := hostAsset()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, release, sudo, want, calls string }{
		{"a release file that is no JSON", "{", "", "release.json: ", ""},
		{"nothing pinned", pinFor(t), "", cli + ": " + ErrNotPinned.Error(), ""},
		{"no daemon pinned", pinFor(t, cli), "", daemon + ": " + ErrNotPinned.Error(), ""},
		{"no root", pinFor(t, cli, daemon), "exit 1", "sudo: exit status 1", "-n true\n-v"},
		{"the directory cannot be made", pinFor(t, cli, daemon), `[ "$2" = true ]`, "sudo install: exit status 1",
			"-n true\n-n -- install -d -o root -g root -m 0755 " + libexecDir},
	} {
		sudo := newFakeSudo(t, c.sudo)
		pinned(t, c.release)
		got, err := ensureBins(context.Background())
		refused(t, c.name, err, c.want)
		if got != "" || sudo.calls() != c.calls {
			t.Errorf("%s: binary %q, sudo %q; want sudo %q", c.name, got, sudo.calls(), c.calls)
		}
	}
}

// Only root's own copies of both pinned files are left as they are.
func TestWhenTheBinariesAreInstalledAgain(t *testing.T) {
	roots := systemBinary(t)
	body, err := os.ReadFile(roots)
	if err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(t.TempDir(), "copy")
	if err := os.WriteFile(mine, body, 0o700); err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(body)
	sum := hex.EncodeToString(h[:])
	pin := Pin{Version: "v0", SHA256: map[string]string{"good": sum, "old": strings.Repeat("a", 64)}}
	for _, c := range []struct {
		name, cliName, daemonName, cli, daemon string
		want                                   bool
	}{
		{"both pinned and root's", "good", "good", roots, roots, false},
		{"no daemon on this platform", "good", "", roots, mine, false},
		{"an old winglink", "old", "good", roots, roots, true},
		{"a winglink with no pin", "unknown", "good", roots, roots, true},
		{"the user's winglink", "good", "good", mine, roots, true},
		{"an old winglinkd", "good", "old", roots, roots, true},
		{"the user's winglinkd", "good", "good", roots, mine, true},
	} {
		if got := needsInstall(pin, c.cliName, c.daemonName, c.cli, c.daemon); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// A winglink on the user's own PATH is never the one that is used, so without root's there is nothing to stop.
func TestTheUsersWinglinkIsNotUsed(t *testing.T) {
	if installed, _ := binPaths(); rootOwned(installed) == nil {
		t.Skip("Winglink is installed here") //nolint:forbidigo // Status and Stop would act on the real one
	}
	ctx := context.Background()
	sudo := newFakeSudo(t, "exit 1")
	_, err := CLI()
	refused(t, "none", err, "winglink is not installed: ")
	script(t, filepath.Join(sudo.dir, "winglink"), onlineStatus)
	cli, err := CLI()
	refused(t, "the user's", err, "winglink is not owned by root")
	if cli != "" {
		t.Errorf("the user's: %q", cli)
	}
	if ip, peers := Status(ctx); ip != "" || peers != 0 {
		t.Errorf("status %q with %d peers from the user's winglink", ip, peers)
	}
	if err := Stop(ctx); err != nil || sudo.calls() != "" {
		t.Errorf("stop: %v, sudo %q", err, sudo.calls())
	}
}
