package health

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/nodeapi"
)

// A worker refused for its version slows its reports down, as every other
// machine does.
func TestAWorkersRefusedReportIsAnUpgradeRequired(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUpgradeRequired)
		_, _ = w.Write([]byte(`{"error":"client_outdated","min_version":"9.0.0"}`))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { nodeapi.NoteLatest("") })

	cfg := &config.Config{}
	cfg.Provider.URL = srv.URL
	cfg.Provider.NodeToken = "node-token"
	r := NewReporter(cfg, nil, stubLLM{})
	err := r.sendNodeHealth(context.Background(), "green", nil, "")
	if !nodeapi.IsUpgradeRequired(err) {
		t.Fatalf("err = %v, want upgrade required", err)
	}
}
