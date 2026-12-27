package setup

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Flockadoo/flockadoo/internal/config"
)

func devNull(t *testing.T) *os.File {
	t.Helper()
	f, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// A service and a container without -i get the null device as their input. It
// is a character device, as a terminal is, but nobody can answer there.
func TestTheNullDeviceIsNotATerminal(t *testing.T) {
	null := devNull(t)
	if isTTY(null) {
		t.Errorf("%s counts as a terminal", os.DevNull)
	}
	in := os.Stdin
	os.Stdin = null
	t.Cleanup(func() { os.Stdin = in })
	if IsInteractive() {
		t.Errorf("a client with its input from %s counts as interactive", os.DevNull)
	}
}

// auto_start: false holds for a service. The client asked its null input
// whether to start the engine, and took no answer for a yes.
func TestAServiceDoesNotStartTheEngineAgainstTheConfig(t *testing.T) {
	cfg := &config.Config{}
	cfg.Provider.Engine = "vllm"
	cfg.Provider.LLMURL = "http://127.0.0.1:1"
	cfg.Provider.URL = "http://127.0.0.1:1"
	cfg.Provider.EngineBin = dummyEngineBin(t)
	cfg.Provider.AutoStart = false
	cfg.Logging.LogDir = t.TempDir()

	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if _, err := EnsureOnStartAt(ctx, cfg, path, Streams{In: devNull(t), Out: &out}); err != nil {
		t.Errorf("EnsureOnStartAt: %v", err)
	}
	if strings.Contains(out.String(), "Start it now?") || !strings.Contains(out.String(), "Skipping vLLM start.") {
		t.Errorf("printed %q, want the start skipped without a question", out.String())
	}
}
