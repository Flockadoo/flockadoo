package setup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/engine"
)

// A provider may build llama.cpp and point engine_bin at it. Setup uses that
// binary, and offers the pinned build only when it is older than the minimum.

func fakeLlama(t *testing.T, build string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "llama-server")
	line := "version: 1.2.0-dev (build " + build + ", commit 76559a2)"
	body := "#!/bin/sh\necho '" + line + "' >&2\n"
	if runtime.GOOS == "windows" {
		bin += ".cmd"
		body = "@echo " + line + " 1>&2\r\n"
	}
	if err := os.WriteFile(bin, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// setupLlama runs setup --engine llama_cpp --yes with engine_bin set to bin.
// The install, if any, provides installed. It returns the saved engine_bin,
// the number of installs and the output.
func setupLlama(t *testing.T, bin, installed string) (saved string, installs int, output string) {
	t.Helper()
	singlePlan(t)
	detectEngine = func(kind engine.Kind) engine.Detected {
		if installs == 0 {
			return engine.Detected{Kind: kind}
		}
		return engine.Detected{Kind: kind, Found: true, Bin: installed}
	}
	installEngine = func(context.Context, engine.Kind, string, io.Writer) error {
		installs++
		return nil
	}
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfg := config.Defaults()
	cfg.Provider.Engine, cfg.Provider.EngineBin = "llama_cpp", bin
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := Execute(Options{
		ConfigPath: cfgPath, Engine: "llama_cpp", Model: "Qwen/Qwen3-0.6B", APIKey: "k",
		OfflineCatalog: filepath.Join("testdata", "catalog.json"), Yes: true, Install: true, NoStart: true,
	}, Streams{In: strings.NewReader(""), Out: &out, Err: &out})
	if err != nil {
		t.Fatalf("Execute: %v\n%s", err, out.String())
	}
	got, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	return got.Provider.EngineBin, installs, out.String()
}

func TestSetupUsesTheLlamaServerEngineBinNames(t *testing.T) {
	for _, build := range []string{"13501", "1"} { // 1: built from a shallow clone
		bin := fakeLlama(t, build)
		if saved, installs, out := setupLlama(t, bin, ""); saved != bin || installs != 0 {
			t.Errorf("build %s: engine_bin %q after %d installs, want %q and none\n%s", build, saved, installs, bin, out)
		}
	}
}

func TestSetupReplacesAnOldLlamaCpp(t *testing.T) {
	pinned := fakeLlama(t, "13501")
	saved, installs, out := setupLlama(t, fakeLlama(t, "11770"), pinned)
	if saved != pinned || installs != 1 {
		t.Errorf("engine_bin %q after %d installs, want %q and one", saved, installs, pinned)
	}
	if !strings.Contains(out, "llama.cpp b11770 is installed. Flockadoo needs llama.cpp b13501 or newer.") {
		t.Errorf("the output does not say why:\n%s", out)
	}
}

// A vLLM provider picks llama.cpp and the install fails. engine_bin must not
// keep naming vLLM, or the next setup would run vLLM as llama.cpp instead of
// the llama-server the provider then built.
func TestAFailedLlamaInstallDoesNotKeepVLLMsBinary(t *testing.T) {
	singlePlan(t)
	vllm, _ := fakeServeBin(t, "0.34.0")
	detectEngine = func(kind engine.Kind) engine.Detected { return engine.Detected{Kind: kind} }
	installEngine = func(context.Context, engine.Kind, string, io.Writer) error { return errors.New("glibc is too old") }
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfg := config.Defaults()
	cfg.Provider.EngineBin = vllm
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	run := func() string {
		t.Helper()
		err := Execute(Options{
			ConfigPath: cfgPath, Engine: "llama_cpp", Model: "Qwen/Qwen3-0.6B", APIKey: "k",
			OfflineCatalog: filepath.Join("testdata", "catalog.json"), Yes: true, Install: true, NoStart: true,
		}, Streams{In: strings.NewReader(""), Out: &out, Err: &out})
		if err != nil {
			t.Fatalf("Execute: %v\n%s", err, out.String())
		}
		got, err := config.Load(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		return got.Provider.EngineBin
	}
	if bin := run(); bin == vllm {
		t.Errorf("after the failed install engine_bin is still %s", bin)
	}
	built := fakeLlama(t, "13501")
	detectEngine = func(kind engine.Kind) engine.Detected {
		return engine.Detected{Kind: kind, Found: true, Bin: built}
	}
	if bin := run(); bin != built {
		t.Errorf("engine_bin %q, want the llama-server on the PATH, %q\n%s", bin, built, out.String())
	}
}

// Clients up to 0.53.2 saved engine llama_cpp with vLLM's engine_bin when the
// install failed. Setup must install llama.cpp then, not run vLLM as it.
func TestSetupRepairsAConfigThatNamesVLLMAsLlamaCpp(t *testing.T) {
	vllm, _ := fakeServeBin(t, "0.34.0")
	pinned := fakeLlama(t, "13501")
	if saved, installs, out := setupLlama(t, vllm, pinned); saved != pinned || installs != 1 {
		t.Errorf("engine_bin %q after %d installs, want %q and one\n%s", saved, installs, pinned, out)
	}
}

func TestEngineBinIsKeptOnlyForItsOwnEngine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		goos, saved, bin string
		kind             engine.Kind
		keep             bool
	}{
		{"linux", "vllm", "/venv/bin/vllm", engine.KindVLLM, true},
		{"darwin", "vllm", "/venv/bin/vllm", engine.KindVLLMMetal, true}, // vllm is vLLM Metal on a Mac
		{"linux", "llama_cpp", "/src/build/bin/llama-server", engine.KindLlamaCpp, true},
		{"linux", "llama_cpp", "/venv/bin/vllm", engine.KindLlamaCpp, false},
		{"linux", "vllm", "/venv/bin/vllm", engine.KindLlamaCpp, false},
		{"linux", "llama_cpp", "/src/build/bin/llama-server", engine.KindVLLM, false},
	} {
		if got := keepsEngineBin(tc.goos, tc.saved, tc.bin, tc.kind); got != tc.keep {
			t.Errorf("%+v: keep = %v", tc, got)
		}
	}
}
