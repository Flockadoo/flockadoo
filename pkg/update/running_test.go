package update

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/config"
)

// The running client is looked for on the port of the config in use.
func TestTheRunningClientIsFoundThroughTheConfigInUse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	cfg := config.Defaults()
	cfg.Server.Port = srv.Listener.Addr().(*net.TCPAddr).Port
	path := filepath.Join(t.TempDir(), "other.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	running, err := daemonRunning(context.Background(), path)
	if err != nil || !running {
		t.Fatalf("running = %v, %v; want the client on the config's port", running, err)
	}
}
