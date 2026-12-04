package setup

import (
	"strings"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/engine"
	"github.com/Flockadoo/flockadoo/pkg/winglink"
)

// The flock's commit comes from the server and is later saved, put on the
// engine command and printed inside a command for the operator to run, so only
// a full commit is taken.
func TestAFlockRevisionThatIsNotACommitIsRefused(t *testing.T) {
	good := strings.Repeat("a1", 20)
	for _, bad := range []string{"$(touch /tmp/x)", good + ";touch x", good[:39], good + "0", "main", "--help", strings.Repeat("g", 40)} {
		cfg := &config.Config{}
		cfg.Provider.Engine, cfg.Provider.Model, cfg.Provider.HFRevision = "vllm", "org/model", good
		_, err := applyFlock(cfg, engine.Spec{Bin: "vllm"}, winglink.Remote{HFRevision: bad})
		if err == nil {
			t.Errorf("%q was accepted", bad)
		}
		if cfg.Provider.HFRevision != good {
			t.Errorf("%q replaced the saved commit: %q", bad, cfg.Provider.HFRevision)
		}
	}
}
