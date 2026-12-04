package winglink

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Flockadoo/flockadoo/pkg/nodeapi"
	"github.com/Flockadoo/flockadoo/pkg/version"
)

// The server's version gate answers 426 to a call that names no client version.
func TestFlockCallsCarryTheClientVersion(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	if _, err := FetchSession(context.Background(), srv.URL, "k"); err != nil {
		t.Fatal(err)
	}
	if got.Get(nodeapi.HeaderClientVersion) != version.Version || got.Get("User-Agent") != version.UserAgent() {
		t.Fatalf("version %q, user agent %q", got.Get(nodeapi.HeaderClientVersion), got.Get("User-Agent"))
	}
}
