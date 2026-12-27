//go:build !windows

package health

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/gpu"
)

func writeTool(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
}

// nodeReport is the body of the one report a worker with cfg sends.
func nodeReport(t *testing.T, cfg *config.Config) map[string]any {
	t.Helper()
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		if err := json.NewDecoder(req.Body).Decode(&got); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	cfg.Provider.URL, cfg.Provider.FlockRole, cfg.Provider.NodeToken = srv.URL, "worker", "node-token"
	if err := NewReporter(cfg, nil, stubLLM{}).SendHealthReport(context.Background()); err != nil {
		t.Fatal(err)
	}
	return got
}

// Only a vLLM worker's version comes from its binary; no other engine's binary
// is run.
func TestOnlyAVLLMWorkerIsAskedItsVersion(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "engine")
	writeTool(t, bin, "echo 'vllm 0.33.0'")
	for engine, want := range map[string]any{"vllm": "0.33.0", "llama_cpp": nil, "something-else": nil} {
		cfg := &config.Config{}
		cfg.Provider.Engine, cfg.Provider.EngineBin = engine, bin
		if got := nodeReport(t, cfg)["engine_version"]; got != want {
			t.Errorf("%s: engine_version %v, want %v", engine, got, want)
		}
	}
}

// The report carries the GPU the monitor read, and "Unknown" when it could not.
func TestTheReportsGPUIsTheMonitors(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	r := NewReporter(&config.Config{}, &gpu.Monitor{}, nil)
	if got := r.gpuInfo(t.Context()); got == nil || got.ProductName != "Unknown" {
		t.Errorf("without nvidia-smi: %+v, want Unknown", got)
	}

	writeTool(t, filepath.Join(dir, "nvidia-smi"), `echo '<nvidia_smi_log><attached_gpus>1</attached_gpus><gpu><product_name>NVIDIA A100</product_name></gpu></nvidia_smi_log>'`)
	r = NewReporter(&config.Config{}, &gpu.Monitor{}, nil)
	if got := r.gpuInfo(t.Context()); got == nil || got.ProductName != "NVIDIA A100" {
		t.Errorf("got %+v, want the NVIDIA A100", got)
	}
}
