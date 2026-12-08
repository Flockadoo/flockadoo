package winglink

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"testing"
)

// The server's POST /api/provider/network/node/leave takes the node token
// as the bearer and no body (flockadoo-server pkg/api/provider NodeLeave).
func TestLeavePostsNodeToken(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		if r.Method != http.MethodPost || r.URL.Path != "/api/provider/network/node/leave" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer node-tok" {
			t.Errorf("Authorization = %q", got)
		}
		if body, _ := io.ReadAll(r.Body); len(body) != 0 {
			t.Errorf("body = %q, want none", body)
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	if err := Leave(context.Background(), srv.URL, "node-tok"); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("Leave did not call the server")
	}
}

func TestLeaveReportsServerRefusal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid node token", http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	if err := Leave(context.Background(), srv.URL, "old"); err == nil {
		t.Fatal("Leave = nil on a 401")
	}
}

// Only pgrep's "no match" (exit 1) means winglinkd is gone. A pgrep that
// cannot run says nothing about the daemon.
func TestDaemonGone(t *testing.T) {
	ctx := context.Background()
	if gone, err := daemonGone(nil); gone || err != nil {
		t.Fatalf("pgrep found it: gone=%v err=%v", gone, err)
	}
	if gone, err := daemonGone(exec.CommandContext(ctx, "sh", "-c", "exit 1").Run()); !gone || err != nil {
		t.Fatalf("exit 1: gone=%v err=%v", gone, err)
	}
	if gone, err := daemonGone(exec.CommandContext(ctx, "sh", "-c", "exit 3").Run()); gone || err == nil {
		t.Fatalf("exit 3: gone=%v err=%v", gone, err)
	}
	if gone, err := daemonGone(exec.CommandContext(ctx, "flockadoo-no-such-pgrep").Run()); gone || err == nil {
		t.Fatalf("missing pgrep: gone=%v err=%v", gone, err)
	}
}
