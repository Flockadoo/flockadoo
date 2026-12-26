package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/config"
)

// vLLM 0.30.0 is the oldest release Flockadoo supports: the YaRN override is a
// rope_parameters dict, which needs the transformers 5 handling every release
// from 0.30 has. vLLM Metal reports the vLLM release it runs. llama.cpp's
// oldest is b13501, the build the client pins. A version that cannot be read is not treated as old.
func TestTooOld(t *testing.T) {
	t.Parallel()
	cases := []struct {
		kind    Kind
		version string
		old     bool
	}{
		{KindVLLM, "0.29.9", true},
		{KindVLLM, "0.29.2", true},
		{KindVLLM, "0.11.0", true},
		{KindVLLMMetal, "0.29.0", true},
		{KindVLLM, "0.30.0", false},
		{KindVLLM, "0.34.0", false},
		{KindVLLM, "0.31.0.post1", false},
		{KindVLLM, "1.0.0", false},
		{KindVLLMMetal, "0.33.0", false},
		{KindVLLM, "", false},
		{KindVLLM, "dev", false},
		{KindLlamaCpp, "b11770", true},
		{KindLlamaCpp, "b13500", true},
		{KindLlamaCpp, "b13501", false},
		{KindLlamaCpp, "b14000", false},
		// A shallow clone counts only the commits it fetched: one, then more
		// after each git pull.
		{KindLlamaCpp, "b150", false},
		{KindLlamaCpp, "b999", false},
		{KindLlamaCpp, "b1000", true},
		{KindLlamaCpp, "11770", false}, // not a llama.cpp build name
		{KindLlamaCpp, "b1", false},
		{KindLlamaCpp, "b0", false},
		{KindLlamaCpp, "", false},
		{KindLlamaCpp, "0.1.0", false},
	}
	for _, tc := range cases {
		if got := TooOld(tc.kind, tc.version); got != tc.old {
			t.Errorf("TooOld(%s, %q) = %v, want %v", tc.kind, tc.version, got, tc.old)
		}
	}
}

func TestCheckVersionNamesTheReleaseTheMinimumAndTheFix(t *testing.T) {
	t.Parallel()
	err := CheckVersion(KindVLLM, "0.29.2")
	if !errors.Is(err, ErrEngineTooOld) {
		t.Fatalf("CheckVersion = %v", err)
	}
	for _, want := range []string{"0.29.2", "0.30.0", "flockadoo setup"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q does not mention %s", err, want)
		}
	}
	llama := CheckVersion(KindLlamaCpp, "b11770")
	if !errors.Is(llama, ErrEngineTooOld) || !strings.Contains(llama.Error(), "llama.cpp b13501 or newer") || strings.Contains(llama.Error(), "vLLM") {
		t.Errorf("llama.cpp b11770: %v", llama)
	}
	// The engine outlives the client, so setup alone leaves the old one serving.
	if !strings.Contains(err.Error(), "Stop it") {
		t.Errorf("%q does not say to stop the running engine", err)
	}
	if err := CheckVersion(KindVLLM, "0.30.0"); err != nil {
		t.Fatalf("0.30.0: %v", err)
	}
}

// oldVLLM is a vllm that reports 0.29.2 and, if anyone runs `serve`, leaves a
// marker file behind.
func oldVLLM(t *testing.T) (bin, marker string) {
	t.Helper()
	dir := t.TempDir()
	marker = filepath.Join(dir, "served")
	bin = filepath.Join(dir, "vllm")
	body := "#!/bin/sh\nif [ \"$1\" = serve ]; then : > '" + marker + "'; exit 1; fi\necho vLLM version 0.29.2\n"
	if runtime.GOOS == "windows" {
		bin += ".cmd"
		body = "@if \"%1\"==\"serve\" (type nul > \"" + marker + "\" & exit /b 1)\r\n@echo vLLM version 0.29.2\r\n"
	}
	if err := os.WriteFile(bin, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, marker
}

// Auto-start never starts a vLLM older than the minimum.
func TestStartAndWaitRefusesAnOldVLLM(t *testing.T) {
	bin, marker := oldVLLM(t)
	cfg := &config.Config{}
	cfg.Provider.Engine = "vllm"
	cfg.Provider.Model = "Qwen/Qwen3-0.6B"
	cfg.Provider.EngineBin = bin
	cfg.Provider.LLMURL = "http://127.0.0.1:1" // nothing listens on port 1
	err := StartAndWait(context.Background(), cfg, t.TempDir())
	if !errors.Is(err, ErrEngineTooOld) {
		t.Fatalf("StartAndWait = %v, want ErrEngineTooOld", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("the old vLLM was started")
	}
}

// Auto-start never starts a llama.cpp older than the minimum either.
func TestStartAndWaitRefusesAnOldLlamaCpp(t *testing.T) {
	cfg := &config.Config{}
	cfg.Provider.Engine = "llama_cpp"
	cfg.Provider.Model = "Qwen/Qwen3-0.6B"
	cfg.Provider.EngineBin = stderrVersion(t, "version: 11770 (39da130fc)")
	cfg.Provider.LLMURL = "http://127.0.0.1:1" // nothing listens on port 1
	if err := StartAndWait(t.Context(), cfg, t.TempDir()); !errors.Is(err, ErrEngineTooOld) {
		t.Fatalf("StartAndWait = %v, want ErrEngineTooOld", err)
	}
}
