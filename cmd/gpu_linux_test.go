package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/gpu"
)

// monitorOf is a GPU monitor whose nvidia-smi is a script with this body.
func monitorOf(t *testing.T, body string) *gpu.Monitor {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nvidia-smi"), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	m, err := gpu.NewMonitor()
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func twoGPUs(utilization int) string {
	return fmt.Sprintf(`echo '<nvidia_smi_log><attached_gpus>2</attached_gpus><gpu><product_name>NVIDIA X</product_name>`+
		`<fb_memory_usage><total>1000 MiB</total><used>1 MiB</used><free>999 MiB</free></fb_memory_usage>`+
		`<utilization><gpu_util>%d %%</gpu_util></utilization></gpu></nvidia_smi_log>'`, utilization)
}

// A result measured on a GPU more than 20% busy says so.
func TestABusyGPUIsRecorded(t *testing.T) {
	for name, tc := range map[string]struct {
		program string
		busy    bool
	}{
		"20%":                {twoGPUs(20), false},
		"21%":                {twoGPUs(21), true},
		"no answer about it": {"exit 9", false},
	} {
		t.Run(name, func(t *testing.T) {
			m := &machine{cfg: vllmConfig(), gpu: monitorOf(t, tc.program)}
			if got := m.run(t); got.saved.Concurrency != 16 || got.saved.GPUBusy != tc.busy {
				t.Errorf("saved %+v, want 16 with a busy GPU: %v", got.saved, tc.busy)
			}
		})
	}
}

// Other GPUs are another deployment. GPUs that cannot be read are left out.
func TestTheFingerprintNamesTheGPUs(t *testing.T) {
	digest := engineArgsDigest(nil)
	for program, want := range map[string]string{
		twoGPUs(0): "m|vllm||NVIDIA X|2|0|" + digest + "||",
		"exit 9":   "m|vllm||0|" + digest + "||",
	} {
		cfg := &config.Config{}
		cfg.Provider.Model = "m"
		cfg.Provider.Engine = "vllm"
		if got := deploymentFingerprint(context.Background(), cfg, listLLM{}, monitorOf(t, program)); got != want {
			t.Errorf("fingerprint %q, want %q", got, want)
		}
	}
}
