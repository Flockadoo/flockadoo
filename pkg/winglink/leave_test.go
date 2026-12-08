package winglink

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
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
