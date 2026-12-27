//go:build !windows

package winglink

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const (
	onlineStatus  = `echo '{"BackendState":"Running","Self":{"ID":"n1","Online":true,"TailscaleIPs":["fd7a::1","198.18.0.4"]}}'`
	offlineStatus = `echo '{"BackendState":"Running","Self":{"ID":"n1","Online":false,"TailscaleIPs":["198.18.0.4"]}}'`
)

// The daemon counts as up once status answers with JSON; until then the error says what the CLI said.
func TestWhetherTheDaemonAnswers(t *testing.T) {
	for _, c := range []struct{ name, status, want string }{
		{"online", onlineStatus, ""},
		{"JSON and a failure", offlineStatus + "; exit 1", ""},
		{"nothing said", "exit 0", "empty status"},
		{"an error with a message", "echo ' is winglinkd running? ' >&2; exit 1", "is winglinkd running?"},
		{"an error without a message", "exit 3", "exit status 3"},
	} {
		got := ""
		if err := daemonReady(context.Background(), fakeCLI(t, c.status, "exit 1")); err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestTheNodesStateIsRead(t *testing.T) {
	for _, c := range []struct {
		name, status, ip string
		want             nodeState
		fails            bool
	}{
		{"status answers", onlineStatus, "exit 1", nodeState{IP: "198.18.0.4", ID: "n1", Online: true}, false},
		{"status fails", "exit 1", "echo 198.18.0.9", nodeState{IP: "198.18.0.9"}, false},
		{"status is no JSON", "echo Logged out.", "echo 198.18.0.9", nodeState{IP: "198.18.0.9"}, false},
		{"neither answers", "exit 1", "exit 1", nodeState{}, true},
		{"no address", "exit 1", "exit 0", nodeState{}, true},
	} {
		got, err := readState(context.Background(), fakeCLI(t, c.status, c.ip))
		if got != c.want || (err != nil) != c.fails {
			t.Errorf("%s: %+v, %v; want %+v, an error: %v", c.name, got, err, c.want, c.fails)
		}
	}
}

// after answers `first` for n calls and `then` from there on.
func after(t *testing.T, n, first, then string) string {
	t.Helper()
	calls := t.TempDir() + "/calls"
	return "echo x >> '" + calls + "'; if [ $(wc -l < '" + calls + "') -le " + n + " ]; then " + first + "; else " + then + "; fi"
}

func TestJoiningWaitsUntilTheNodeIsOnline(t *testing.T) {
	const noAddress = `echo '{"BackendState":"Running","Self":{"ID":"n1","Online":true}}'`
	for name, first := range map[string]string{"offline": offlineStatus, "online without an address": noAddress, "no answer": "exit 1"} {
		cli := fakeCLI(t, after(t, "3", first, onlineStatus), "exit 1")
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			ip, id, err := waitOnline(context.Background(), cli)
			if ip != "198.18.0.4" || id != "n1" || err != nil {
				t.Errorf("%s: %q, %q, %v", name, ip, id, err)
			}
			if took := time.Since(start); took != 600*time.Millisecond {
				t.Errorf("%s: took %s, want three waits of 200ms", name, took)
			}
		})
	}
}

// A node that never gets online ends the wait after 15 seconds, with the last reason.
// The fake gets online far later, so that a wait without an end fails and does not hang.
func TestJoiningGivesUp(t *testing.T) {
	for first, want := range map[string]string{offlineStatus: "winglink is offline", "exit 1": "exit status 7"} {
		cli := fakeCLI(t, after(t, "120", first, onlineStatus), "exit 7")
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			ip, id, err := waitOnline(context.Background(), cli)
			if ip != "" || id != "" || err == nil || err.Error() != want {
				t.Errorf("%q, %q, %v; want %q", ip, id, err, want)
			}
			if took := time.Since(start); took < 15*time.Second || took > 16*time.Second {
				t.Errorf("gave up after %s, want 15s", took)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := waitOnline(ctx, fakeCLI(t, offlineStatus, "exit 1")); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

// A daemon that already answers is not started again; one of the user's own is never started as root.
func TestOnlyRootsDaemonIsStarted(t *testing.T) {
	sudo := newFakeSudo(t, "")
	if err := ensureDaemon(context.Background(), fakeCLI(t, onlineStatus, "exit 1")); err != nil {
		t.Errorf("a daemon that answers: %v", err)
	}
	cli := fakeCLI(t, "exit 1", "exit 1")
	script(t, strings.TrimSuffix(cli, "winglink")+"winglinkd", "")
	if err := ensureDaemon(context.Background(), cli); err == nil || !strings.Contains(err.Error(), "winglinkd is not owned by root") {
		t.Errorf("a daemon of the user's: %v", err)
	}
	if got := sudo.calls(); got != "" {
		t.Errorf("ran sudo: %q", got)
	}
}
