package setup

import (
	"bytes"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/internal/testenv/fakeplatform"
	"github.com/Flockadoo/flockadoo/pkg/engine"
)

// Hidden models plan, HM0/HM2 (review of #116): a Team Flock worker has only
// its join code during setup, and must still see the flock's model when the
// catalog hides it from strangers (Llama-3.3-70B on Charles's flock), or it
// would serve an alias-only command unlike the master's. Setup asks the
// catalog with the credential it holds.
func TestAFlockWorkerAsksTheCatalogWithItsJoinCode(t *testing.T) {
	singlePlan(t)
	flockPlan = func(*config.Config) (flockSettings, error) {
		return flockSettings{Role: "worker", Name: "flockadoo-flock1", Model: "org/m", ServiceType: "vllm", VLLMVersion: "0.31.0"}, nil
	}
	detectEngine = func(kind engine.Kind) engine.Detected { return engine.Detected{Kind: kind, Found: true, Bin: "vllm"} }
	plat := fakeplatform.New(t, "k")
	plat.Set(http.MethodGet, "/api/models/approved-builds", fakeplatform.JSON(http.StatusOK, map[string]any{"object": "list", "data": []map[string]any{
		{"id": "e1", "alias": "org/m", "service_type": "vllm", "hf_repo": "org/m-weights", "hf_ref": "main", "is_active": true, "max_model_len": 4096},
	}}))
	var out, errBuf bytes.Buffer
	err := Execute(Options{
		ConfigPath: filepath.Join(t.TempDir(), "config.yaml"),
		APIKey:     "join-abc",
		CatalogURL: plat.URL,
	}, Streams{In: strings.NewReader("n\n"), Out: &out, Err: &errBuf})
	if err != nil {
		t.Fatalf("Execute: %v\n%s\n%s", err, out.String(), errBuf.String())
	}
	reqs := plat.Requests(http.MethodGet, "/api/models/approved-builds")
	if len(reqs) == 0 {
		t.Fatal("setup never asked the catalog")
	}
	for _, r := range reqs {
		if got := r.Header.Get("Authorization"); got != "Bearer join-abc" {
			t.Fatalf("a catalog request carried %q, want the join code", got)
		}
	}
}
