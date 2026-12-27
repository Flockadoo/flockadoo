package setup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/engine"
)

func TestMain(m *testing.M) {
	prepareFlock = func(*config.Config, *engine.Spec) error { return nil }
	// No test reads the process table of the machine running it.
	scanOrphans = func(context.Context) ([]engine.Orphan, error) { return nil, nil }
	// No test reads the catalog or the hardware to check a start.
	checkStartFit = func(context.Context, *config.Config, []engine.Orphan) error { return nil }
	// No test reads the machine's memory to choose a memory share.
	chooseShare = func(context.Context, *config.Config, engine.Kind, []string) ShareChoice { return ShareChoice{} }
	// Nor its GPUs to split vLLM across them.
	countGPUs = func(context.Context) int { return 0 }
	// No test installs an engine: one that expects an install replaces this.
	installEngine = refuseInstall
	flockPlan = func(*config.Config) (flockSettings, error) {
		return flockSettings{Role: "single"}, nil
	}
	os.Exit(m.Run())
}

func refuseInstall(context.Context, engine.Kind, string, io.Writer) error {
	return errors.New("test: no engine is installed here")
}

func TestExecuteMultiPreparesFlock(t *testing.T) {
	called := false
	prepareFlock = func(cfg *config.Config, spec *engine.Spec) error {
		called = true
		cfg.Provider.FlockRole = "master"
		return nil
	}
	t.Cleanup(func() {
		prepareFlock = func(*config.Config, *engine.Spec) error { return nil }
	})

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	var out, errBuf bytes.Buffer
	err := Execute(Options{
		ConfigPath:     cfgPath,
		Engine:         "vllm",
		Model:          "Qwen/Qwen3-0.6B",
		APIKey:         "sk-test",
		OfflineCatalog: filepath.Join("testdata", "catalog.json"),
		Yes:            true,
		NoStart:        true,
	}, Streams{In: strings.NewReader(""), Out: &out, Err: &errBuf})
	if err != nil {
		t.Fatalf("Execute: %v\n%s", err, errBuf.String())
	}
	if !called {
		t.Fatal("prepareFlock was not called")
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.FlockRole != "master" {
		t.Fatalf("flock_role = %q", cfg.Provider.FlockRole)
	}
}

func singlePlan(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		flockPlan = func(*config.Config) (flockSettings, error) {
			return flockSettings{Role: "single"}, nil
		}
		detectEngine = engine.Detect
		installEngine = refuseInstall
	})
}

func TestExecuteMasterUsesFlockModel(t *testing.T) {
	singlePlan(t)
	flockPlan = func(*config.Config) (flockSettings, error) {
		return flockSettings{
			Role: "master", Name: "flockadoo-flock1",
			Model: "Qwen/Qwen3-0.6B", DisplayName: "Qwen3 0.6B", ServiceType: "vllm",
		}, nil
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	var out, errBuf bytes.Buffer
	err := Execute(Options{
		ConfigPath:     cfgPath,
		APIKey:         "sk-flock",
		OfflineCatalog: filepath.Join("testdata", "catalog.json"),
		Yes:            true,
		NoStart:        true,
	}, Streams{In: strings.NewReader(""), Out: &out, Err: &errBuf})
	if err != nil {
		t.Fatalf("Execute: %v\n%s\n%s", err, out.String(), errBuf.String())
	}
	if strings.Contains(out.String(), "Models that should fit") {
		t.Fatalf("Team Flock setup showed the single-machine list:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "Team Flock flockadoo-flock1") || !strings.Contains(out.String(), "Qwen3 0.6B (Qwen/Qwen3-0.6B)") {
		t.Fatalf("stdout = %s", out.String())
	}
	serve := "vllm serve Qwen/Qwen3-0.6B"
	if engine.RuntimeKind(runtime.GOOS, engine.KindVLLM) == engine.KindLlamaCpp {
		serve = "llama-server" // Windows remaps vllm onto llama.cpp.
	}
	if !strings.Contains(out.String(), serve) && !strings.Contains(out.String(), "serve Qwen/Qwen3-0.6B") {
		t.Fatalf("missing serve command:\n%s", out.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.Model != "Qwen/Qwen3-0.6B" {
		t.Fatalf("model = %q", cfg.Provider.Model)
	}
}

func TestExecuteWorkerInstallsAndConfirms(t *testing.T) {
	singlePlan(t)
	useShare(t, ShareChoice{Share: 0.81})
	flockPlan = func(*config.Config) (flockSettings, error) {
		return flockSettings{
			Role: "worker", Name: "flockadoo-flock1",
			Model: "Qwen/Qwen3-0.6B", DisplayName: "Qwen3 0.6B", ServiceType: "vllm",
			VLLMVersion: "0.31.0",
		}, nil
	}
	calls := 0
	detectEngine = func(kind engine.Kind) engine.Detected {
		calls++
		if calls == 1 {
			return engine.Detected{Kind: kind}
		}
		return engine.Detected{Kind: kind, Found: true, Bin: "vllm"}
	}
	installed := false
	installEngine = func(_ context.Context, kind engine.Kind, _ string, _ io.Writer) error {
		installed = true
		if kind != engine.RuntimeKind(runtime.GOOS, engine.KindVLLM) {
			t.Errorf("installed %s", kind)
		}
		return nil
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	var out, errBuf bytes.Buffer
	err := Execute(Options{
		ConfigPath:     cfgPath,
		APIKey:         "join-abc",
		OfflineCatalog: filepath.Join("testdata", "catalog.json"),
	}, Streams{In: strings.NewReader("n\n"), Out: &out, Err: &errBuf})
	if err != nil {
		t.Fatalf("Execute: %v\n%s\n%s", err, out.String(), errBuf.String())
	}
	if !installed {
		t.Fatal("vLLM was not installed")
	}
	text := out.String()
	if strings.Contains(text, "Models that should fit") || strings.Contains(text, "Inference engine:") || strings.Contains(text, "Install it now?") {
		t.Fatalf("worker was prompted:\n%s", text)
	}
	if !strings.Contains(text, "Joining Team Flock flockadoo-flock1") || !strings.Contains(text, "Qwen3 0.6B (Qwen/Qwen3-0.6B)") {
		t.Fatalf("stdout = %s", text)
	}
	if !strings.Contains(text, "Run this after the master is up") || !strings.Contains(text, docsFlockWorker) {
		t.Fatalf("did not print the worker command:\n%s", text)
	}
	if !strings.Contains(text, "--gpu-memory-utilization 0.81") {
		t.Fatalf("the worker command does not carry the memory share:\n%s", text)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.Model != "Qwen/Qwen3-0.6B" {
		t.Fatalf("model = %q", cfg.Provider.Model)
	}
}

func TestExecuteYesWritesConfig(t *testing.T) {
	t.Setenv("FLOCKADOO_URL", "")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	catalog := filepath.Join("testdata", "catalog.json")

	var out, errBuf bytes.Buffer
	opts := Options{
		ConfigPath:     cfgPath,
		Engine:         "vllm",
		Model:          "Qwen/Qwen3-0.6B",
		APIKey:         "test-key-123",
		OfflineCatalog: catalog,
		Yes:            true,
		NoStart:        true,
	}
	if err := Execute(opts, Streams{In: strings.NewReader(""), Out: &out, Err: &errBuf}); err != nil {
		t.Fatalf("Execute: %v\nstdout=%s\nstderr=%s", err, out.String(), errBuf.String())
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Provider.APIKey != "test-key-123" {
		t.Errorf("api_key = %q", cfg.Provider.APIKey)
	}
	want := engine.RuntimeKind(runtime.GOOS, engine.KindVLLM)
	if cfg.Provider.Engine != string(want) || cfg.PlatformType() != engine.PlatformType(want) {
		t.Errorf("engine/type = %q/%q, want %s/%s", cfg.Provider.Engine, cfg.PlatformType(), want, engine.PlatformType(want))
	}
	if cfg.Provider.Model != "Qwen/Qwen3-0.6B" {
		t.Errorf("model = %q", cfg.Provider.Model)
	}
	if cfg.Provider.URL != config.DefaultPlatformURL {
		t.Errorf("url = %q", cfg.Provider.URL)
	}
	if !strings.Contains(out.String(), "flockadoo setup") {
		t.Errorf("stdout should mention re-run: %s", out.String())
	}
}

// An engine the user runs: setup records its URL and never installs or starts one.
func TestExecuteYesExternalEngine(t *testing.T) {
	for _, found := range []bool{true, false} {
		t.Run(fmt.Sprintf("found=%v", found), func(t *testing.T) {
			singlePlan(t)
			detectEngine = func(kind engine.Kind) engine.Detected {
				if found {
					return engine.Detected{Kind: kind, Found: true, Bin: "/opt/vllm/bin/vllm"}
				}
				return engine.Detected{Kind: kind}
			}
			installEngine = func(context.Context, engine.Kind, string, io.Writer) error {
				t.Error("setup installed an engine")
				return nil
			}
			cfgPath := filepath.Join(t.TempDir(), "config.yaml")
			var out, errBuf bytes.Buffer
			err := Execute(Options{
				ConfigPath:     cfgPath,
				Engine:         "vllm",
				Model:          "Qwen/Qwen3-0.6B",
				APIKey:         "k",
				OfflineCatalog: filepath.Join("testdata", "catalog.json"),
				Yes:            true,
				Install:        true,
				LLMURL:         "http://host.docker.internal:8000",
				Port:           9090,
			}, Streams{In: strings.NewReader(""), Out: &out, Err: &errBuf})
			if err != nil {
				t.Fatalf("Execute: %v\n%s\n%s", err, out.String(), errBuf.String())
			}
			cfg, err := config.Load(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Provider.LLMURL != "http://host.docker.internal:8000" {
				t.Errorf("llm_url = %q", cfg.Provider.LLMURL)
			}
			if cfg.Server.Port != 9090 {
				t.Errorf("port = %d", cfg.Server.Port)
			}
			if cfg.Provider.Model != "Qwen/Qwen3-0.6B" {
				t.Errorf("model = %q", cfg.Provider.Model)
			}
			if cfg.Provider.AutoStart {
				t.Error("auto_start is on")
			}
			if strings.Contains(out.String(), "Skipping install") {
				t.Errorf("printed an install hint:\n%s", out.String())
			}
		})
	}
}

func TestExecuteYesVLLM(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	var out, errBuf bytes.Buffer
	opts := Options{
		ConfigPath:     cfgPath,
		Engine:         "vllm",
		Model:          "Qwen/Qwen3-0.6B",
		APIKey:         "k",
		OfflineCatalog: filepath.Join("testdata", "catalog.json"),
		Yes:            true,
		NoStart:        true,
	}
	if err := Execute(opts, Streams{In: strings.NewReader(""), Out: &out, Err: &errBuf}); err != nil {
		t.Fatalf("Execute: %v\n%s\n%s", err, out.String(), errBuf.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	want := engine.RuntimeKind(runtime.GOOS, engine.KindVLLM)
	if cfg.Provider.Engine != string(want) || cfg.PlatformType() != engine.PlatformType(want) {
		t.Errorf("engine/type = %q/%q, want %s/%s", cfg.Provider.Engine, cfg.PlatformType(), want, engine.PlatformType(want))
	}
	if cfg.Provider.LLMURL != engine.DefaultURL(want) {
		t.Errorf("llm_url = %q, want %s", cfg.Provider.LLMURL, engine.DefaultURL(want))
	}
}

func TestExecuteYesFreeToken(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	var out bytes.Buffer
	opts := Options{
		ConfigPath:     cfgPath,
		Engine:         "llama_cpp",
		Model:          "Qwen/Qwen3-0.6B",
		APIKey:         "k",
		OfflineCatalog: filepath.Join("testdata", "catalog.json"),
		Yes:            true,
		NoStart:        true,
	}
	if err := Execute(opts, Streams{In: strings.NewReader(""), Out: &out, Err: os.Stderr}); err != nil {
		t.Fatalf("Execute: %v\n%s", err, out.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.Engine != "llama_cpp" || cfg.PlatformType() != "llama_cpp" {
		t.Errorf("engine/type = %q/%q", cfg.Provider.Engine, cfg.PlatformType())
	}
	if cfg.Provider.LLMURL != "http://127.0.0.1:8081" {
		t.Errorf("llm_url = %q", cfg.Provider.LLMURL)
	}
	if cfg.Provider.GGUFFile != "qwen3-0.6b-q4_k_m.gguf" {
		t.Errorf("gguf_file = %q", cfg.Provider.GGUFFile)
	}
}

func TestResolveEngineRemapsServiceTypeVLLM(t *testing.T) {
	tests := []struct {
		goos, in string
		want     engine.Kind
	}{
		{"windows", "vllm", engine.KindLlamaCpp},
		{"darwin", "vllm", engine.KindVLLMMetal},
		{"linux", "vllm", engine.KindVLLM},
		{"windows", "llama_cpp", engine.KindLlamaCpp},
		{"linux", "llama_cpp", engine.KindLlamaCpp},
		{"darwin", "vllm-metal", engine.KindVLLMMetal},
	}
	for _, tt := range tests {
		got, err := resolveEngine(tt.goos, tt.in)
		if err != nil {
			t.Fatalf("resolveEngine(%q, %q): %v", tt.goos, tt.in, err)
		}
		if got != tt.want {
			t.Errorf("resolveEngine(%q, %q) = %s, want %s", tt.goos, tt.in, got, tt.want)
		}
	}
	if _, err := resolveEngine("linux", "nope"); err == nil {
		t.Fatal("expected unknown engine error")
	}
}

func TestExecuteYesVLLMWindowsUsesFreeToken(t *testing.T) {
	orig := hostGOOS
	hostGOOS = "windows"
	t.Cleanup(func() { hostGOOS = orig })
	t.Setenv("LOCALAPPDATA", t.TempDir())

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	var out, errBuf bytes.Buffer
	opts := Options{
		ConfigPath:     cfgPath,
		Engine:         "vllm",
		Model:          "Qwen/Qwen3-0.6B",
		APIKey:         "k",
		OfflineCatalog: filepath.Join("testdata", "catalog.json"),
		Yes:            true,
		NoStart:        true,
	}
	if err := Execute(opts, Streams{In: strings.NewReader(""), Out: &out, Err: &errBuf}); err != nil {
		t.Fatalf("Execute: %v\n%s\n%s", err, out.String(), errBuf.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.Engine != "llama_cpp" || cfg.PlatformType() != "llama_cpp" {
		t.Errorf("engine/type = %q/%q, want llama_cpp/llama_cpp", cfg.Provider.Engine, cfg.PlatformType())
	}
	if cfg.Provider.LLMURL != "http://127.0.0.1:8081" {
		t.Errorf("llm_url = %q, want :8081", cfg.Provider.LLMURL)
	}
}

func TestExecuteYesVLLMWindowsRejectsUntagged(t *testing.T) {
	orig := hostGOOS
	hostGOOS = "windows"
	t.Cleanup(func() { hostGOOS = orig })
	t.Setenv("LOCALAPPDATA", t.TempDir())

	err := Execute(Options{
		ConfigPath:     filepath.Join(t.TempDir(), "config.yaml"),
		Engine:         "vllm",
		Model:          "baai/bge-m3",
		APIKey:         "k",
		OfflineCatalog: filepath.Join("testdata", "catalog.json"),
		Yes:            true,
		NoStart:        true,
	}, Streams{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}})
	if err == nil {
		t.Fatal("expected untagged encoder to be rejected on Windows vllm→llama_cpp")
	}
	if !strings.Contains(err.Error(), "baai/bge-m3") {
		t.Errorf("error = %v", err)
	}
}

func TestExecuteYesRequiresKey(t *testing.T) {
	err := Execute(Options{Yes: true, Engine: "vllm", Model: "x", NoStart: true}, Streams{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}})
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestExecuteRerunKeepsServerPort(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	first := Options{
		ConfigPath:     cfgPath,
		Engine:         "vllm",
		Model:          "Qwen/Qwen3-0.6B",
		APIKey:         "first-key",
		OfflineCatalog: filepath.Join("testdata", "catalog.json"),
		Yes:            true,
		NoStart:        true,
	}
	var out bytes.Buffer
	if err := Execute(first, Streams{In: strings.NewReader(""), Out: &out}); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Server.Port = 9090
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	second := first
	second.APIKey = "second-key"
	second.Engine = "vllm"
	second.Model = "Qwen/Qwen3-0.6B"
	out.Reset()
	if err := Execute(second, Streams{In: strings.NewReader(""), Out: &out}); err != nil {
		t.Fatal(err)
	}
	cfg, err = config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Port != 9090 {
		t.Errorf("port = %d, want 9090", cfg.Server.Port)
	}
	wantEngine := string(engine.RuntimeKind(runtime.GOOS, engine.KindVLLM))
	if cfg.Provider.APIKey != "second-key" || cfg.Provider.Engine != wantEngine {
		t.Errorf("key/engine = %q/%q, want second-key/%s", cfg.Provider.APIKey, cfg.Provider.Engine, wantEngine)
	}
}

func TestExecuteURLFromEnv(t *testing.T) {
	t.Setenv("FLOCKADOO_URL", "https://dev.flockadoo.example")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	var out bytes.Buffer
	err := Execute(Options{
		ConfigPath:     cfgPath,
		Engine:         "vllm",
		Model:          "Qwen/Qwen3-0.6B",
		APIKey:         "k",
		OfflineCatalog: filepath.Join("testdata", "catalog.json"),
		Yes:            true,
		NoStart:        true,
	}, Streams{In: strings.NewReader(""), Out: &out, Err: &out})
	if err != nil {
		t.Fatalf("Execute: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "https://dev.flockadoo.example") {
		t.Errorf("stdout should show override URL: %s", out.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.URL != "https://dev.flockadoo.example" {
		t.Errorf("url = %q", cfg.Provider.URL)
	}
}

func TestExecuteCatalogURLFlagBeatsEnv(t *testing.T) {
	t.Setenv("FLOCKADOO_URL", "https://env.example")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	var out bytes.Buffer
	err := Execute(Options{
		ConfigPath:     cfgPath,
		Engine:         "vllm",
		Model:          "Qwen/Qwen3-0.6B",
		APIKey:         "k",
		CatalogURL:     "https://flag.example",
		OfflineCatalog: filepath.Join("testdata", "catalog.json"),
		Yes:            true,
		NoStart:        true,
	}, Streams{In: strings.NewReader(""), Out: &out, Err: &out})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.URL != "https://flag.example" {
		t.Errorf("url = %q, want flag", cfg.Provider.URL)
	}
}

func TestPastedJoinCodeSkipsEngineAndModel(t *testing.T) {
	singlePlan(t)
	t.Setenv("PROVIDER_API_KEY", "sk-already-set")
	flockPlan = func(cfg *config.Config) (flockSettings, error) {
		if cfg.Provider.APIKey != "join-abc" {
			t.Fatalf("api key = %q", cfg.Provider.APIKey)
		}
		return flockSettings{
			Role: "worker", Name: "flockadoo-flock1",
			Model: "Qwen/Qwen3-0.6B", DisplayName: "Qwen3 0.6B", ServiceType: "vllm",
			VLLMVersion: "0.31.0",
		}, nil
	}
	detectEngine = func(kind engine.Kind) engine.Detected {
		return engine.Detected{Kind: kind, Found: true, Bin: "vllm"}
	}
	installEngine = func(context.Context, engine.Kind, string, io.Writer) error { return nil }
	dir := t.TempDir()
	var out, errBuf bytes.Buffer
	err := Execute(Options{
		ConfigPath:     filepath.Join(dir, "config.yaml"),
		OfflineCatalog: filepath.Join("testdata", "catalog.json"),
		NoStart:        true,
	}, Streams{In: strings.NewReader("shown once: join-abc\n"), Out: &out, Err: &errBuf})
	if err != nil {
		t.Fatalf("Execute: %v\n%s\n%s", err, out.String(), errBuf.String())
	}
	text := out.String()
	if strings.Contains(text, "Models that should fit") || strings.Contains(text, "Inference engine:") {
		t.Fatalf("join code still asked for engine or model:\n%s", text)
	}
	if !strings.Contains(text, "Joining Team Flock flockadoo-flock1") || !strings.Contains(text, "Provider API key or join code") {
		t.Fatalf("stdout = %s", text)
	}
}

func TestEnrolledWorkerSkipsKeyPrompt(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	cfg := &config.Config{}
	cfg.Provider.APIKey = "join-spent"
	cfg.Provider.FlockRole = "worker"
	cfg.Provider.NodeToken = "node-abc"
	cfg.Provider.Model = "Qwen/Qwen3-0.6B"
	cfg.Provider.Engine = "vllm"
	cfg.Provider.URL = "https://example.test"
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	prev := flockPlan
	t.Cleanup(func() { flockPlan = prev })
	flockPlan = func(cfg *config.Config) (flockSettings, error) {
		if cfg.Provider.NodeToken != "node-abc" || cfg.Provider.APIKey != "join-spent" {
			t.Fatalf("key %q token %q", cfg.Provider.APIKey, cfg.Provider.NodeToken)
		}
		return flockSettings{Role: "worker", Model: cfg.Provider.Model, ServiceType: "vllm"}, nil
	}
	detectEngine = func(kind engine.Kind) engine.Detected {
		return engine.Detected{Kind: kind, Found: true, Bin: "vllm"}
	}
	var out bytes.Buffer
	err := Execute(Options{
		ConfigPath:     cfgPath,
		Engine:         "vllm",
		OfflineCatalog: filepath.Join("testdata", "catalog.json"),
		NoStart:        true,
	}, Streams{In: strings.NewReader(""), Out: &out, Err: &out})
	if err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if strings.Contains(text, "Provider API key or join code") || !strings.Contains(text, "already in the flock") {
		t.Fatalf("stdout = %s", text)
	}
}

func TestDifferentJoinCodeClearsSavedToken(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	cfg := &config.Config{}
	cfg.Provider.APIKey = "join-spent"
	cfg.Provider.FlockRole = "worker"
	cfg.Provider.NodeToken = "node-abc"
	cfg.Provider.Model = "Qwen/Qwen3-0.6B"
	cfg.Provider.Engine = "vllm"
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	prev := flockPlan
	t.Cleanup(func() {
		flockPlan = prev
		detectEngine = engine.Detect
		installEngine = refuseInstall
	})
	flockPlan = func(cfg *config.Config) (flockSettings, error) {
		if cfg.Provider.APIKey != "join-new" || cfg.Provider.NodeToken != "" {
			t.Fatalf("key %q token %q", cfg.Provider.APIKey, cfg.Provider.NodeToken)
		}
		return flockSettings{Role: "worker", Name: "flockadoo-flock2", Model: "Qwen/Qwen3-0.6B", ServiceType: "vllm", VLLMVersion: "0.31.0"}, nil
	}
	detectEngine = func(kind engine.Kind) engine.Detected {
		return engine.Detected{Kind: kind, Found: true, Bin: "vllm"}
	}
	installEngine = func(context.Context, engine.Kind, string, io.Writer) error { return nil }
	var out bytes.Buffer
	err := Execute(Options{
		ConfigPath:     cfgPath,
		Engine:         "vllm",
		APIKey:         "join-new",
		OfflineCatalog: filepath.Join("testdata", "catalog.json"),
		NoStart:        true,
	}, Streams{In: strings.NewReader(""), Out: &out, Err: &out})
	if err != nil {
		t.Fatal(err)
	}
}

func TestWorkerWaitsForMasterVersion(t *testing.T) {
	if engine.RuntimeKind(runtime.GOOS, engine.KindVLLM) != engine.KindVLLM {
		t.Skip("this OS remaps vLLM") //nolint:forbidigo // platform-specific: this OS serves vLLM with another engine
	}
	singlePlan(t)
	flockPlan = func(*config.Config) (flockSettings, error) {
		return flockSettings{
			Role: "worker", Name: "flockadoo-flock1",
			Model: "Qwen/Qwen3-0.6B", ServiceType: "vllm",
		}, nil
	}
	detectEngine = func(kind engine.Kind) engine.Detected {
		return engine.Detected{Kind: kind}
	}
	installEngine = func(context.Context, engine.Kind, string, io.Writer) error {
		t.Fatal("installed before the master reported a version")
		return nil
	}
	dir := t.TempDir()
	err := Execute(Options{
		ConfigPath:     filepath.Join(dir, "config.yaml"),
		APIKey:         "join-abc",
		OfflineCatalog: filepath.Join("testdata", "catalog.json"),
	}, Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "no vLLM version") {
		t.Fatal(err)
	}
}

func TestWorkerWithInstalledVLLMStillWaitsForMasterVersion(t *testing.T) {
	if engine.RuntimeKind(runtime.GOOS, engine.KindVLLM) != engine.KindVLLM {
		t.Skip("this OS remaps vLLM") //nolint:forbidigo // platform-specific: this OS serves vLLM with another engine
	}
	singlePlan(t)
	flockPlan = func(*config.Config) (flockSettings, error) {
		return flockSettings{
			Role: "worker", Name: "flockadoo-flock1",
			Model: "Qwen/Qwen3-0.6B", ServiceType: "vllm",
		}, nil
	}
	detectEngine = func(kind engine.Kind) engine.Detected {
		return engine.Detected{Kind: kind, Found: true, Bin: "vllm"}
	}
	installEngine = func(context.Context, engine.Kind, string, io.Writer) error {
		t.Fatal("must not install or join without a pin")
		return nil
	}
	dir := t.TempDir()
	err := Execute(Options{
		ConfigPath:     filepath.Join(dir, "config.yaml"),
		APIKey:         "join-abc",
		OfflineCatalog: filepath.Join("testdata", "catalog.json"),
	}, Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "no vLLM version") {
		t.Fatal(err)
	}
}

func fakeVersionBin(t *testing.T, version string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "vllm")
	body := "#!/bin/sh\necho vLLM version " + version + "\n"
	if runtime.GOOS == "windows" {
		bin += ".cmd"
		body = "@echo vLLM version " + version + "\r\n"
	}
	if err := os.WriteFile(bin, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestWorkerInstallFailureDoesNotJoin(t *testing.T) {
	if engine.RuntimeKind(runtime.GOOS, engine.KindVLLM) != engine.KindVLLM {
		t.Skip("this OS remaps vLLM") //nolint:forbidigo // platform-specific: this OS serves vLLM with another engine
	}
	singlePlan(t)
	flockPlan = func(*config.Config) (flockSettings, error) {
		return flockSettings{
			Role: "worker", Name: "flockadoo-flock1",
			Model: "Qwen/Qwen3-0.6B", ServiceType: "vllm",
			VLLMVersion: "0.31.0",
		}, nil
	}
	bin := fakeVersionBin(t, "0.30.0")
	detectEngine = func(kind engine.Kind) engine.Detected {
		return engine.Detected{Kind: kind, Found: true, Bin: bin}
	}
	installEngine = func(context.Context, engine.Kind, string, io.Writer) error {
		return fmt.Errorf("pip failed")
	}
	joined := false
	prevPrepare := prepareFlock
	prepareFlock = func(*config.Config, *engine.Spec) error {
		joined = true
		return nil
	}
	t.Cleanup(func() { prepareFlock = prevPrepare })
	dir := t.TempDir()
	err := Execute(Options{
		ConfigPath:     filepath.Join(dir, "config.yaml"),
		APIKey:         "join-abc",
		OfflineCatalog: filepath.Join("testdata", "catalog.json"),
	}, Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "install vLLM 0.31.0") {
		t.Fatal(err)
	}
	if joined {
		t.Fatal("worker joined after the pinned install failed")
	}
}

func TestWorkerMissingInstallFailureDoesNotJoin(t *testing.T) {
	if engine.RuntimeKind(runtime.GOOS, engine.KindVLLM) != engine.KindVLLM {
		t.Skip("this OS remaps vLLM") //nolint:forbidigo // platform-specific: this OS serves vLLM with another engine
	}
	singlePlan(t)
	flockPlan = func(*config.Config) (flockSettings, error) {
		return flockSettings{
			Role: "worker", Name: "flockadoo-flock1",
			Model: "Qwen/Qwen3-0.6B", ServiceType: "vllm",
			VLLMVersion: "0.31.0",
		}, nil
	}
	detectEngine = func(kind engine.Kind) engine.Detected {
		return engine.Detected{Kind: kind}
	}
	installEngine = func(context.Context, engine.Kind, string, io.Writer) error {
		return fmt.Errorf("pip failed")
	}
	joined := false
	prevPrepare := prepareFlock
	prepareFlock = func(*config.Config, *engine.Spec) error {
		joined = true
		return nil
	}
	t.Cleanup(func() { prepareFlock = prevPrepare })
	dir := t.TempDir()
	err := Execute(Options{
		ConfigPath:     filepath.Join(dir, "config.yaml"),
		APIKey:         "join-abc",
		OfflineCatalog: filepath.Join("testdata", "catalog.json"),
	}, Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "install vLLM") {
		t.Fatal(err)
	}
	if joined {
		t.Fatal("worker joined after install failed")
	}
}

func TestEnrolledWorkerProceedsWithoutPin(t *testing.T) {
	if engine.RuntimeKind(runtime.GOOS, engine.KindVLLM) != engine.KindVLLM {
		t.Skip("this OS remaps vLLM") //nolint:forbidigo // platform-specific: this OS serves vLLM with another engine
	}
	singlePlan(t)
	flockPlan = func(*config.Config) (flockSettings, error) {
		return flockSettings{
			Role: "worker", Name: "flockadoo-flock1",
			Model: "Qwen/Qwen3-0.6B", ServiceType: "vllm",
		}, nil
	}
	detectEngine = func(kind engine.Kind) engine.Detected {
		return engine.Detected{Kind: kind, Found: true, Bin: "vllm"}
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	saved := &config.Config{}
	saved.Provider.FlockRole = "worker"
	saved.Provider.NodeToken = "node-token"
	saved.Provider.Model = "Qwen/Qwen3-0.6B"
	saved.Provider.APIKey = "join-abc"
	if err := config.Save(cfgPath, saved); err != nil {
		t.Fatal(err)
	}
	err := Execute(Options{
		ConfigPath:     cfgPath,
		OfflineCatalog: filepath.Join("testdata", "catalog.json"),
	}, Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMixedGPUWarning(t *testing.T) {
	if mixedGPUWarning("NVIDIA GeForce RTX 5090", "NVIDIA GeForce RTX 4090") == "" {
		t.Fatal("different GPUs should warn")
	}
	if mixedGPUWarning("NVIDIA GeForce RTX 4090", "NVIDIA GeForce RTX 4090") != "" {
		t.Fatal("same GPU should be quiet")
	}
	if mixedGPUWarning("NVIDIA GeForce RTX 5090", "") != "" || mixedGPUWarning("", "NVIDIA GeForce RTX 4090") != "" {
		t.Fatal("missing side should be quiet")
	}
}
