package update

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/version"
)

// An update only goes forward. A minimum above the published release must not
// install that older release over a newer client.
//
// The config names the port of a stand-in for a running client, so an update
// that goes ahead stops there and nothing is ever downloaded.
func TestAMinimumVersionNeverInstallsAnOlderRelease(t *testing.T) {
	old := version.Version
	version.Version = "0.50.0"
	t.Cleanup(func() { version.Version = old })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/client/version" {
			_, _ = io.WriteString(w, `{"latest":"0.49.3","min_supported":"99.0.0"}`)
		}
	}))
	t.Cleanup(srv.Close)
	cfg := config.Defaults()
	cfg.Server.Port = srv.Listener.Addr().(*net.TCPAddr).Port
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}

	err := Apply(context.Background(), srv.URL, path, false, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "not newer") {
		t.Fatalf("err = %v, want the older release refused before anything else", err)
	}
}
