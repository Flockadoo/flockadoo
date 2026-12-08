package health

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/config"
)

// A flock worker that is stopped tells the server so on the way out, so its
// flock turns red now instead of seven minutes after its last report. It does
// not ask the engine binary for its version first: that can take seconds, and
// the process is exiting.
func TestAStoppingWorkerReportsRed(t *testing.T) {
	type call struct{ path, auth, status string }
	calls := make(chan call, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Status        string `json:"status"`
			EngineVersion string `json:"engine_version"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.EngineVersion != "" {
			t.Errorf("the stopping report carries engine version %q; it should not run the engine binary", body.EngineVersion)
		}
		calls <- call{r.URL.Path, r.Header.Get("Authorization"), body.Status}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)

	cfg := &config.Config{}
	cfg.Provider.URL = srv.URL
	cfg.Provider.NodeToken = "node-token"
	cfg.Provider.FlockRole = "worker"
	cfg.Provider.Engine = "vllm"
	cfg.Provider.EngineBin = t.TempDir() + "/vllm-that-must-not-run"
	r := NewReporter(cfg, nil, stubLLM{})
	if err := r.ReportStopping(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case c := <-calls:
		if c.path != "/api/provider/network/node/health" || c.auth != "Bearer node-token" || c.status != "red" {
			t.Errorf("sent %s with %q, status %q; want the node health path, the node token, status red", c.path, c.auth, c.status)
		}
	default:
		t.Fatal("a stopping worker sent no report")
	}
}

// (negative) A solo flock or a Team Flock head sends nothing: its tunnel
// closing already turns it red.
func TestAStoppingHeadSendsNothing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a stopping head called %s", r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	for _, role := range []string{"", "master"} {
		cfg := &config.Config{}
		cfg.Provider.URL = srv.URL
		cfg.Provider.APIKey = "api-key"
		cfg.Provider.FlockRole = role
		if err := NewReporter(cfg, nil, stubLLM{}).ReportStopping(context.Background()); err != nil {
			t.Errorf("role %q: %v", role, err)
		}
	}
}
