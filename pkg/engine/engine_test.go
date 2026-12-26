package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/verify"
)

func TestOptionsFor(t *testing.T) {
	t.Parallel()

	linux := OptionsFor("linux", "amd64", true)
	if len(linux) != 2 || linux[0].Kind != KindVLLM || linux[0].Unavailable != "" || linux[1].Kind != KindLlamaCpp || linux[1].Unavailable != "" {
		t.Fatalf("linux+nvidia = %+v", linux)
	}
	linuxNoGPU := OptionsFor("linux", "amd64", false)
	if len(linuxNoGPU) != 2 || linuxNoGPU[0].Unavailable == "" || linuxNoGPU[1].Unavailable == "" {
		t.Fatalf("linux without nvidia should mark both engines unavailable: %+v", linuxNoGPU)
	}

	mac := OptionsFor("darwin", "arm64", false)
	if len(mac) != 2 || mac[0].Kind != KindVLLMMetal || mac[0].Unavailable != "" || mac[1].Kind != KindLlamaCpp {
		t.Fatalf("darwin arm64 = %+v", mac)
	}
	macIntel := OptionsFor("darwin", "amd64", false)
	if macIntel[0].Unavailable == "" || macIntel[1].Unavailable == "" {
		t.Fatal("intel mac should mark both engines unavailable")
	}

	win := OptionsFor("windows", "amd64", true)
	if len(win) != 1 || win[0].Kind != KindLlamaCpp || win[0].Unavailable != "" {
		t.Fatalf("windows = %+v", win)
	}
	winNoGPU := OptionsFor("windows", "amd64", false)
	if winNoGPU[0].Unavailable == "" {
		t.Fatal("windows without nvidia should mark llama.cpp unavailable")
	}
}

func TestServeSpec(t *testing.T) {
	t.Parallel()

	vllm := ServeSpec(KindVLLM, "vllm", "Qwen/Qwen2.5-7B-Instruct", "Qwen/Qwen2.5-7B-Instruct", ServeOpts{})
	if got := vllm.CommandLine(); got != "vllm serve Qwen/Qwen2.5-7B-Instruct --host 127.0.0.1 --port 8000" {
		t.Errorf("vllm = %q", got)
	}

	ft := ServeSpec(KindLlamaCpp, "llama-server", "Qwen/Qwen2.5-7B-Instruct", "Qwen/Qwen2.5-7B-Instruct-GGUF", ServeOpts{GGUFFile: "qwen2.5-7b-instruct-q4_k_m.gguf"})
	wantArgs := []string{"--hf-repo", "Qwen/Qwen2.5-7B-Instruct-GGUF", "--hf-file", "qwen2.5-7b-instruct-q4_k_m.gguf", "--alias", "Qwen/Qwen2.5-7B-Instruct", "--host", "127.0.0.1", "--port", "8081", "-ngl", "99", "--metrics"}
	if len(ft.Args) != len(wantArgs) {
		t.Fatalf("llama.cpp args = %v", ft.Args)
	}
	for i := range wantArgs {
		if ft.Args[i] != wantArgs[i] {
			t.Fatalf("llama.cpp args = %v", ft.Args)
		}
	}

	metal := ServeSpec(KindVLLMMetal, "/Users/me/.venv-vllm-metal/bin/vllm", "Qwen/Qwen3-0.6B", "Qwen/Qwen3-0.6B", ServeOpts{})
	if metal.Args[0] != "serve" || metal.Args[1] != "Qwen/Qwen3-0.6B" {
		t.Fatalf("metal args = %v", metal.Args)
	}
}

func TestServeSpecWithOpts(t *testing.T) {
	t.Parallel()

	yarn := ServeSpec(KindVLLM, "vllm", "Qwen/Qwen2.5-7B-Instruct", "Qwen/Qwen2.5-7B-Instruct", ServeOpts{
		ToolCallParser:     "hermes",
		MaxModelLen:        131072,
		RopeType:           "yarn",
		RopeBaseContextLen: 32768,
		RopeTheta:          1000000,
	})
	join := strings.Join(yarn.Args, " ")
	for _, s := range []string{
		"--max-model-len 131072",
		"--enable-auto-tool-choice",
		"--tool-call-parser hermes",
		`"rope_type":"yarn"`,
		`"factor":4`,
		`"original_max_position_embeddings":32768`,
	} {
		if !strings.Contains(join, s) {
			t.Fatalf("missing %q in args %v", s, yarn.Args)
		}
	}
	if !strings.Contains(strings.Join(yarn.Env, " "), "VLLM_ALLOW_LONG_MAX_MODEL_LEN=1") {
		t.Fatalf("yarn context missing long-len override: %v", yarn.Env)
	}

	gemma := ServeSpec(KindVLLM, "vllm", "google/gemma-3-4b-it", "google/gemma-3-4b-it", ServeOpts{
		MaxModelLen: 131072,
	})
	join = strings.Join(gemma.Args, " ")
	if strings.Contains(join, "--hf-overrides") {
		t.Fatalf("gemma should not set hf-overrides: %v", gemma.Args)
	}
	if !strings.Contains(join, "--max-model-len 131072") {
		t.Fatalf("gemma missing max-model-len: %v", gemma.Args)
	}

	llama := ServeSpec(KindLlamaCpp, "llama-server", "Qwen/Qwen2.5-7B-Instruct", "Qwen/Qwen2.5-7B-Instruct-GGUF", ServeOpts{
		ToolCallParser: "hermes",
		MaxModelLen:    131072,
		GGUFFile:       "qwen2.5-7b-instruct-q4_k_m.gguf",
	})
	join = strings.Join(llama.Args, " ")
	if strings.Contains(join, "--tool-call-parser") || strings.Contains(join, "--hf-overrides") {
		t.Fatalf("llama.cpp should not pass vLLM parser flags: %v", llama.Args)
	}
	if !strings.Contains(join, "--jinja") || !strings.Contains(join, "-c 131072") {
		t.Fatalf("llama.cpp missing jinja or context: %v", llama.Args)
	}
	plain := ServeSpec(KindLlamaCpp, "llama-server", "m", "org/m", ServeOpts{GGUFFile: "m.gguf"})
	if strings.Contains(strings.Join(plain.Args, " "), "--jinja") {
		t.Fatalf("llama.cpp without a parser must not pass --jinja: %v", plain.Args)
	}
	if strings.Contains(strings.Join(plain.Args, " "), "--embeddings") {
		t.Fatalf("chat model must not pass --embeddings: %v", plain.Args)
	}
}

// vLLM sends a reasoning model's thinking apart from its answer only when it
// is started with --reasoning-parser from the catalog. llama.cpp splits
// thinking out by itself once its chat templates are on (--jinja).
func flagValue(args []string, name string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == name {
			return args[i+1]
		}
	}
	return ""
}

// vLLM applies --hf-overrides with setattr after the config is loaded. On
// transformers 5 a rope_scaling dict replaces rope_parameters and leaves
// rope_theta None, and vLLM crashes at load (peipei, vLLM 0.34.0, 2026-11-18).
// The override is the whole rope_parameters dict, theta included.
func TestYarnOverrideIsACompleteRopeParametersDict(t *testing.T) {
	t.Parallel()
	spec := ServeSpec(KindVLLM, "vllm", "Qwen/Qwen2.5-7B-Instruct", "Qwen/Qwen2.5-7B-Instruct", ServeOpts{
		MaxModelLen:        131072,
		RopeType:           "yarn",
		RopeBaseContextLen: 32768,
		RopeTheta:          1000000,
	})
	want := `{"rope_parameters":{"factor":4,"original_max_position_embeddings":32768,"rope_theta":1000000,"rope_type":"yarn"}}`
	if got := flagValue(spec.Args, "--hf-overrides"); got != want {
		t.Fatalf("--hf-overrides = %s\nwant            %s", got, want)
	}
	if strings.Join(spec.Env, " ") != "VLLM_ALLOW_LONG_MAX_MODEL_LEN=1" {
		t.Fatalf("env = %v", spec.Env)
	}
	// The display form pastes into a shell as one argument.
	if !strings.Contains(spec.Display(), `--hf-overrides '{"rope_parameters":`) {
		t.Fatalf("display = %s", spec.Display())
	}
}

// A YaRN row without rope_theta (a catalog from an older node, or a config
// saved before the field) gets no override and no long-context switch: vLLM
// then refuses the long --max-model-len itself instead of serving a model with
// broken positions. Validate says what is wrong.
func TestRopeRowWithoutThetaIsRefused(t *testing.T) {
	t.Parallel()
	opts := ServeOpts{MaxModelLen: 131072, RopeType: "yarn", RopeBaseContextLen: 32768}
	spec := ServeSpec(KindVLLM, "vllm", "Qwen/Qwen2.5-7B-Instruct", "Qwen/Qwen2.5-7B-Instruct", opts)
	if flagValue(spec.Args, "--hf-overrides") != "" {
		t.Fatalf("partial override sent: %v", spec.Args)
	}
	if len(spec.Env) != 0 {
		t.Fatalf("long-context switch without YaRN: %v", spec.Env)
	}
	err := opts.Validate()
	if !errors.Is(err, ErrIncompleteRope) || !strings.Contains(err.Error(), "rope_theta") {
		t.Fatalf("Validate = %v", err)
	}
	// Complete, and none at all, are both fine.
	opts.RopeTheta = 1000000
	if err := opts.Validate(); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if err := (ServeOpts{MaxModelLen: 131072}).Validate(); err != nil {
		t.Fatalf("no rope: %v", err)
	}
}

func TestServeOptsFromCatalogCopiesRopeTheta(t *testing.T) {
	t.Parallel()
	yarn, base, maxLen, theta := "yarn", int64(32768), int64(131072), 1000000.0
	opts := ServeOptsFromCatalog(verify.CatalogEntry{
		Alias: "Qwen/Qwen2.5-7B-Instruct", MaxModelLen: &maxLen,
		RopeType: &yarn, RopeBaseContextLen: &base, RopeTheta: &theta,
	})
	if opts.RopeType != "yarn" || opts.RopeBaseContextLen != 32768 || opts.RopeTheta != 1000000 {
		t.Fatalf("opts = %+v", opts)
	}
}

// Auto-start, the flock refresh and printSavedCommand rebuild the command
// from the saved config through one helper, so no field is left behind.
func TestServeOptsFromConfigCarriesEveryServeFlag(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{}
	cfg.Provider.ToolCallParser = "hermes"
	cfg.Provider.ReasoningParser = "deepseek_r1"
	cfg.Provider.MaxModelLen = 131072
	cfg.Provider.RopeType = "yarn"
	cfg.Provider.RopeBaseContextLen = 32768
	cfg.Provider.RopeTheta = 1000000
	cfg.Provider.GGUFFile = "m.gguf"
	cfg.Provider.Task = "chat"
	want := ServeOpts{
		ToolCallParser: "hermes", ReasoningParser: "deepseek_r1", MaxModelLen: 131072,
		RopeType: "yarn", RopeBaseContextLen: 32768, RopeTheta: 1000000,
		GGUFFile: "m.gguf", Task: "chat",
	}
	if got := ServeOptsFromConfig(cfg); got != want {
		t.Fatalf("ServeOptsFromConfig = %+v\nwant %+v", got, want)
	}
}

// A config saved before rope_theta existed cannot start the engine; the
// operator is told to run setup again, which saves the catalog's theta.
func TestSpecFromConfigRefusesAnIncompleteRopeRow(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{}
	cfg.Provider.Engine = "vllm"
	cfg.Provider.Model = "Qwen/Qwen2.5-7B-Instruct"
	cfg.Provider.MaxModelLen = 131072
	cfg.Provider.RopeType = "yarn"
	cfg.Provider.RopeBaseContextLen = 32768
	_, err := SpecFromConfig(cfg)
	if !errors.Is(err, ErrIncompleteRope) || !strings.Contains(err.Error(), "flockadoo setup") {
		t.Fatalf("SpecFromConfig = %v", err)
	}
	cfg.Provider.RopeTheta = 1000000
	spec, err := SpecFromConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(flagValue(spec.Args, "--hf-overrides"), `"rope_theta":1000000`) {
		t.Fatalf("args = %v", spec.Args)
	}
}

func TestServeSpecReasoningParser(t *testing.T) {
	t.Parallel()

	parser := " qwen3 "
	opts := ServeOptsFromCatalog(verify.CatalogEntry{Alias: "qwen/qwen3.6-35b-a3b", ReasoningParser: &parser})
	if opts.ReasoningParser != "qwen3" {
		t.Fatalf("from catalog = %q", opts.ReasoningParser)
	}
	vllm := strings.Join(ServeSpec(KindVLLMMetal, "vllm", "qwen/qwen3.6-35b-a3b", "", opts).Args, " ")
	if !strings.Contains(vllm, "--reasoning-parser qwen3") {
		t.Fatalf("vLLM args = %s", vllm)
	}
	plain := strings.Join(ServeSpec(KindVLLM, "vllm", "Qwen/Qwen2.5-7B-Instruct", "", ServeOpts{}).Args, " ")
	if strings.Contains(plain, "reasoning-parser") {
		t.Fatalf("a model that does not reason got a parser: %s", plain)
	}

	llama := ServeSpec(KindLlamaCpp, "llama-server", "m", "org/m", ServeOpts{GGUFFile: "m.gguf", ReasoningParser: "qwen3"}).Args
	if join := strings.Join(llama, " "); !strings.Contains(join, "--jinja") || strings.Contains(join, "reasoning-parser") {
		t.Fatalf("llama.cpp args = %s", join)
	}
	both := ServeSpec(KindLlamaCpp, "llama-server", "m", "org/m", ServeOpts{GGUFFile: "m.gguf", ToolCallParser: "hermes", ReasoningParser: "qwen3"}).Args
	if n := strings.Count(strings.Join(both, " "), "--jinja"); n != 1 {
		t.Fatalf("--jinja %d times: %v", n, both)
	}
}

// Auto-start rebuilds the command from the saved config, parser included.
func TestSpecFromConfigPassesTheReasoningParser(t *testing.T) {
	cfg := &config.Config{}
	cfg.Provider.Engine = "vllm-metal"
	cfg.Provider.Model = "qwen/qwen3.6-35b-a3b"
	cfg.Provider.ReasoningParser = "qwen3"
	spec, err := SpecFromConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(spec.Args, " "), "--reasoning-parser qwen3") {
		t.Fatalf("args = %v", spec.Args)
	}
}

func TestServeSpecEmbedding(t *testing.T) {
	t.Parallel()

	llama := ServeSpec(KindLlamaCpp, "llama-server", "baai/bge-m3", "gpustack/bge-m3-GGUF", ServeOpts{
		GGUFFile: "bge-m3-Q8_0.gguf",
		Task:     "embedding",
	})
	if !hasArg(llama.Args, "--embeddings") {
		t.Fatalf("llama.cpp embedding model missing --embeddings: %v", llama.Args)
	}
	vllm := ServeSpec(KindVLLM, "vllm", "baai/bge-m3", "BAAI/bge-m3", ServeOpts{Task: "embedding"})
	if hasArg(vllm.Args, "--embeddings") {
		t.Fatalf("vLLM must not get llama.cpp --embeddings: %v", vllm.Args)
	}

	cfg := &config.Config{}
	cfg.Provider.Engine = "llama_cpp"
	cfg.Provider.Model = "baai/bge-m3"
	cfg.Provider.GGUFFile = "bge-m3-Q8_0.gguf"
	cfg.Provider.Task = "embedding"
	spec, err := SpecFromConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !hasArg(spec.Args, "--embeddings") {
		t.Fatalf("spec from config missing --embeddings: %v", spec.Args)
	}
}

func TestHFRepo(t *testing.T) {
	t.Parallel()
	repo := "Qwen/Qwen3-0.6B"
	entry := verify.CatalogEntry{Alias: "Qwen/Qwen3-0.6B", HFRepo: &repo}
	if got := HFRepo(entry); got != repo {
		t.Errorf("got %q", got)
	}
}

func TestHealthy(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":[{"id":"Qwen/Qwen3-0.6B"}]}`))
	}))
	t.Cleanup(srv.Close)

	if !Healthy(context.Background(), KindVLLM, srv.URL) {
		t.Fatal("expected vllm healthy")
	}
	if Healthy(context.Background(), KindVLLM, "http://127.0.0.1:1") {
		t.Fatal("refused port should be unhealthy")
	}
	if PortOpen(context.Background(), srv.URL) {
		// httptest listens; PortOpen should see it
	} else {
		t.Fatal("expected PortOpen on httptest server")
	}
	if PortOpen(context.Background(), "http://127.0.0.1:1") {
		t.Fatal("refused port should not be open")
	}

	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	t.Cleanup(empty.Close)
	if Healthy(context.Background(), KindVLLM, empty.URL) {
		t.Fatal("empty model list must not count as healthy")
	}

	vllm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":[{"id":"Qwen/Qwen3.6-35B-A3B"}]}`))
	}))
	t.Cleanup(vllm.Close)
	if !Healthy(context.Background(), KindVLLM, vllm.URL) {
		t.Fatal("expected vllm healthy")
	}
	if Healthy(context.Background(), KindLlamaCpp, vllm.URL) {
		t.Fatal("llama.cpp must not treat /v1/models as ready")
	}

	notReady := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	t.Cleanup(notReady.Close)
	if Healthy(context.Background(), KindLlamaCpp, notReady.URL) {
		t.Fatal("4xx must not count as healthy")
	}
}

func TestHealthyFreeTokenHealth(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string
		want bool
	}{
		{name: "ok", body: `{"status":"ok","model":"Qwen/Qwen2.5-Coder-7B-Instruct","uptime_s":12}`, want: true},
		{name: "loading", body: `{"status":"loading","phase":"weights","progress":{"done_bytes":1,"total_bytes":4},"model":"Qwen/Qwen2.5-Coder-7B-Instruct"}`, want: false},
		{name: "error", body: `{"status":"error","message":"backend worker is gone"}`, want: false},
		{name: "empty", body: `{}`, want: false},
		{name: "not json", body: `ok`, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/health" {
					http.NotFound(w, r)
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(tt.body))
			}))
			t.Cleanup(srv.Close)
			got := Healthy(context.Background(), KindLlamaCpp, srv.URL)
			if got != tt.want {
				t.Fatalf("Healthy(llama_cpp, %s) = %v, want %v", tt.name, got, tt.want)
			}
		})
	}
}

func TestMasterJoinAddr(t *testing.T) {
	t.Parallel()
	master := []string{
		"serve", "Qwen/Qwen2.5-Coder-32B-Instruct",
		"--nnodes", "2", "--node-rank", "0",
		"--master-addr", "198.18.0.1", "--master-port", "29501",
	}
	if got := MasterJoinAddr(master); got != "198.18.0.1:29501" {
		t.Fatalf("MasterJoinAddr = %q", got)
	}
	headless := append(master, "--headless")
	if got := MasterJoinAddr(headless); got != "" {
		t.Fatalf("headless MasterJoinAddr = %q", got)
	}
	if !Headless(headless) || Headless(master) {
		t.Fatal("Headless")
	}
	worker := append([]string{}, master...)
	for i := 0; i < len(worker)-1; i++ {
		if worker[i] == "--node-rank" {
			worker[i+1] = "1"
		}
	}
	if got := MasterJoinAddr(worker); got != "" {
		t.Fatalf("worker MasterJoinAddr = %q", got)
	}
}

func TestMasterURL(t *testing.T) {
	t.Parallel()
	worker := []string{
		"serve", "Qwen/Qwen2.5-7B-Instruct",
		"--host", "198.18.0.2", "--port", "8000",
		"--master-addr", "198.18.0.1", "--master-port", "29501",
		"--headless",
	}
	if got := MasterURL(worker); got != "http://198.18.0.1:8000" {
		t.Fatalf("MasterURL = %q", got)
	}
	master := []string{
		"serve", "Qwen/Qwen2.5-7B-Instruct",
		"--port", "8000", "--master-addr", "198.18.0.1",
	}
	if got := MasterURL(master); got != "" {
		t.Fatalf("master MasterURL = %q", got)
	}
}

func TestNodeSlots(t *testing.T) {
	t.Parallel()
	online, need := NodeSlots(true, 1, 2)
	if online != 2 || need != 2 {
		t.Fatalf("self+peer = %d/%d", online, need)
	}
	online, need = NodeSlots(true, 0, 2)
	if online != 1 || need != 2 {
		t.Fatalf("self only = %d/%d", online, need)
	}
	online, need = NodeSlots(true, 5, 2)
	if online != 2 || need != 2 {
		t.Fatalf("capped = %d/%d", online, need)
	}
	if _, need = NodeSlots(true, 0, 1); need != 0 {
		t.Fatalf("single node need = %d", need)
	}
}

func TestWorkerSlots(t *testing.T) {
	t.Parallel()
	joined, need := WorkerSlots(0, 2)
	if joined != 0 || need != 1 {
		t.Fatalf("WorkerSlots(0, 2) = %d/%d", joined, need)
	}
	joined, need = WorkerSlots(3, 2)
	if joined != 1 || need != 1 {
		t.Fatalf("WorkerSlots(3, 2) = %d/%d", joined, need)
	}
	if _, need = WorkerSlots(1, 1); need != 0 {
		t.Fatalf("single node need = %d", need)
	}
}

func TestWaitListen(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	addr := ln.Addr().(*net.TCPAddr)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := WaitListen(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(addr.Port)), 20*time.Millisecond, nil); err != nil {
		t.Fatal(err)
	}
}

func TestWaitHealthyProcessExit(t *testing.T) {
	t.Parallel()
	exited := make(chan error, 1)
	exited <- fmt.Errorf("exit 1")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := WaitHealthy(ctx, KindLlamaCpp, "http://127.0.0.1:1", 50*time.Millisecond, exited)
	if err == nil || !strings.Contains(err.Error(), "process exited") {
		t.Fatalf("got %v", err)
	}
}

func TestLabel(t *testing.T) {
	t.Parallel()
	if got := Label(Kind("")); got != "vLLM" {
		t.Errorf("Label(default) = %q, want vLLM", got)
	}
	if got := Label(KindLlamaCpp); got != "llama.cpp" {
		t.Errorf("Label(llama_cpp) = %q, want llama.cpp", got)
	}
	if got := Label(KindVLLMMetal); got != "vLLM Metal" {
		t.Errorf("Label(vllm-metal) = %q, want vLLM Metal", got)
	}
}

func TestMasterState(t *testing.T) {
	if got := MasterState(context.Background(), KindVLLM, "http://127.0.0.1:1", nil, 0); got != "not started" {
		t.Fatalf("not started = %q", got)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	port := ln.Addr().(*net.TCPAddr).Port
	args := []string{
		"serve", "m", "--nnodes", "2", "--node-rank", "0",
		"--master-addr", "127.0.0.1", "--master-port", strconv.Itoa(port),
	}
	if got := MasterState(context.Background(), KindVLLM, "http://127.0.0.1:1", args, 0); got != "waiting for workers (0/1)" {
		t.Fatalf("waiting = %q", got)
	}
	if got := MasterState(context.Background(), KindVLLM, "http://127.0.0.1:1", args, 1); got != "loading" {
		t.Fatalf("loading = %q", got)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
	}))
	t.Cleanup(srv.Close)
	if got := MasterState(context.Background(), KindVLLM, srv.URL, args, 0); got != "ready" {
		t.Fatalf("ready = %q", got)
	}
}

func TestWorkerAlive(t *testing.T) {
	old := processAlive
	processAlive = func([]string) bool { return true }
	t.Cleanup(func() { processAlive = old })
	if !WorkerAlive(KindVLLM, []string{"serve", "--headless"}) {
		t.Fatal("vllm headless")
	}
	if WorkerAlive(KindVLLM, []string{"serve"}) {
		t.Fatal("not headless")
	}
	if WorkerAlive(KindLlamaCpp, []string{"--headless"}) {
		t.Fatal("llama.cpp has no worker command yet")
	}
}

func TestSpecFromConfigUsesSavedCommand(t *testing.T) {
	cfg := &config.Config{}
	cfg.Provider.Engine = "vllm"
	cfg.Provider.Model = "Qwen/Qwen3-0.6B"
	cfg.Provider.EngineArgs = []string{"serve", "Qwen/Qwen3-0.6B", "--host", "198.18.0.2", "--headless"}
	cfg.Provider.EngineEnv = []string{"VLLM_HOST_IP=198.18.0.2"}
	cfg.Provider.LLMURL = "http://198.18.0.2:8000"
	spec, err := SpecFromConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	line := spec.Display()
	if !strings.Contains(line, "VLLM_HOST_IP=198.18.0.2") || !strings.Contains(line, "--headless") {
		t.Fatalf("display = %q", line)
	}
	if spec.URL != "http://198.18.0.2:8000" {
		t.Fatalf("url = %q", spec.URL)
	}
}

func TestStartAndWaitAlreadyHealthy(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"Qwen/Qwen3-0.6B"}]}`))
	}))
	t.Cleanup(srv.Close)

	cfg := &config.Config{}
	cfg.Provider.Engine = "vllm"
	cfg.Provider.LLMURL = srv.URL
	cfg.Provider.AutoStart = false
	if err := StartAndWait(context.Background(), cfg, t.TempDir()); err != nil {
		t.Fatalf("StartAndWait: %v", err)
	}
}

func TestPlatformTypeCatalog(t *testing.T) {
	t.Parallel()
	if PlatformType(KindLlamaCpp) != "llama_cpp" || CatalogType(KindVLLMMetal) != "vllm" || PlatformType(KindVLLM) != "vllm" {
		t.Fatal("llama.cpp uses llama_cpp; vLLM engines use vllm")
	}
	if CompatKind("windows", "vllm") != KindLlamaCpp {
		t.Fatal("windows vllm catalog is llama.cpp")
	}
	if CompatKind("darwin", "vllm") != KindVLLMMetal {
		t.Fatal("darwin vllm catalog is vLLM Metal")
	}
	if CompatKind("linux", "vllm") != KindVLLM {
		t.Fatal("linux vllm catalog is vLLM")
	}
	if CompatKind("linux", "llama_cpp") != KindLlamaCpp {
		t.Fatal("linux llama_cpp catalog is llama.cpp")
	}
	if CompatKind("windows", "custom") != KindLlamaCpp {
		t.Fatal("unknown provider type on windows is llama.cpp")
	}
	if CompatKind("linux", "") != KindVLLM {
		t.Fatal("empty provider type on linux is vLLM")
	}
	if RuntimeKind("windows", KindVLLM) != KindLlamaCpp {
		t.Fatal("windows --engine vllm installs llama.cpp")
	}
	if RuntimeKind("darwin", KindVLLM) != KindVLLMMetal {
		t.Fatal("darwin --engine vllm installs vLLM Metal")
	}
	if RuntimeKind("linux", KindVLLM) != KindVLLM {
		t.Fatal("linux --engine vllm stays CUDA vLLM")
	}
	if RuntimeKind("linux", KindLlamaCpp) != KindLlamaCpp {
		t.Fatal("explicit llama_cpp is not remapped")
	}
	if RuntimeKind("windows", KindVLLMMetal) != KindVLLMMetal {
		t.Fatal("explicit vllm-metal is not remapped")
	}
	_ = runtime.GOOS
}

// An override needs all four RoPE settings: with any one missing, Validate
// says so and the command carries none of them.
func TestARopeRowMissingAnySettingSendsNoOverride(t *testing.T) {
	t.Parallel()
	full := ServeOpts{MaxModelLen: 131072, RopeType: "yarn", RopeBaseContextLen: 32768, RopeTheta: 1000000}
	for name, tc := range map[string]struct {
		drop  func(*ServeOpts)
		valid bool
	}{
		"complete":   {func(*ServeOpts) {}, true},
		"no type":    {func(o *ServeOpts) { o.RopeType = "" }, true}, // no RoPE row at all
		"no max len": {func(o *ServeOpts) { o.MaxModelLen = 0 }, false},
		"no base":    {func(o *ServeOpts) { o.RopeBaseContextLen = 0 }, false},
		"no theta":   {func(o *ServeOpts) { o.RopeTheta = 0 }, false},
	} {
		opts := full
		tc.drop(&opts)
		if err := opts.Validate(); (err == nil) != tc.valid || err != nil && !errors.Is(err, ErrIncompleteRope) {
			t.Errorf("%s: Validate = %v, want valid %v", name, err, tc.valid)
		}
		spec := ServeSpec(KindVLLM, "vllm", "org/m", "org/m", opts)
		if sent := hasArg(spec.Args, "--hf-overrides"); sent != (name == "complete") {
			t.Errorf("%s: --hf-overrides sent = %v: %v", name, sent, spec.Args)
		}
	}
}

// A context no longer than the model's own needs no permission from vLLM.
func TestAContextTheModelHasNeedsNoLongContextSwitch(t *testing.T) {
	t.Parallel()
	spec := ServeSpec(KindVLLM, "vllm", "org/m", "org/m", ServeOpts{MaxModelLen: 32768, RopeType: "yarn", RopeBaseContextLen: 32768, RopeTheta: 1000000})
	if len(spec.Env) != 0 {
		t.Errorf("env = %v, want none", spec.Env)
	}
}

func TestTheCommandNamesItsProgramAndTheAlias(t *testing.T) {
	t.Parallel()
	for kind, name := range map[Kind]string{KindVLLM: "vllm", KindVLLMMetal: "vllm", KindLlamaCpp: "llama-server"} {
		if got := ServeSpec(kind, "", "m", "org/m", ServeOpts{}).Bin; got != name {
			t.Errorf("%s without a program: %q, want %q", kind, got, name)
		}
		if got := ServeSpec(kind, "/opt/engine", "m", "org/m", ServeOpts{}).Bin; got != "/opt/engine" {
			t.Errorf("%s: program %q, want the one given", kind, got)
		}
	}
	// Requests name the alias, so vLLM must answer to it.
	if got := flagValue(ServeSpec(KindVLLM, "vllm", "alias", "org/m", ServeOpts{}).Args, "--served-model-name"); got != "alias" {
		t.Errorf("--served-model-name = %q, want alias", got)
	}
	for _, alias := range []string{"", "org/m"} {
		if args := ServeSpec(KindVLLM, "vllm", alias, "org/m", ServeOpts{}).Args; hasArg(args, "--served-model-name") {
			t.Errorf("alias %q needs no --served-model-name: %v", alias, args)
		}
	}
	if got := (Spec{Bin: "vllm"}).Display(); got != "vllm" {
		t.Errorf("a command without environment displays as %q", got)
	}
}

// llama.cpp serves a cached file only when both the commit and the cache are
// known; otherwise it fetches the repo itself.
func TestLlamaCppNeedsTheCommitAndTheCacheToServeAFile(t *testing.T) {
	t.Parallel()
	for _, opts := range []ServeOpts{{GGUFFile: "m.gguf", Revision: pinned}, {GGUFFile: "m.gguf", HubCache: "/cache"}} {
		args := ServeSpec(KindLlamaCpp, "llama-server", "m", "org/m-GGUF", opts).Args
		if hasArg(args, "-m") || flagValue(args, "--hf-repo") != "org/m-GGUF" {
			t.Errorf("%+v: args %v, want --hf-repo org/m-GGUF", opts, args)
		}
	}
}

func TestHFRepoFallsBackToTheAlias(t *testing.T) {
	t.Parallel()
	blank, padded := "  ", " org/m "
	for _, tc := range []struct {
		repo *string
		want string
	}{{nil, "alias"}, {&blank, "alias"}, {&padded, "org/m"}} {
		if got := HFRepo(verify.CatalogEntry{Alias: "alias", HFRepo: tc.repo}); got != tc.want {
			t.Errorf("HFRepo = %q, want %q", got, tc.want)
		}
	}
}

// Flags that are missing, incomplete or for one machine name no master.
func TestAnIncompleteFlockCommandNamesNoMaster(t *testing.T) {
	t.Parallel()
	for _, line := range []string{
		"--nnodes 1 --node-rank 0 --master-addr 198.18.0.1 --master-port 29501",
		"--nnodes x --node-rank 0 --master-addr 198.18.0.1 --master-port 29501",
		"--nnodes 2 --node-rank 0 --master-addr 198.18.0.1",
		"--nnodes 2 --node-rank 0 --master-port 29501",
		"--nnodes 2 --node-rank 0 --master-addr 198.18.0.1 --master-port",
	} {
		if got := MasterJoinAddr(strings.Fields(line)); got != "" {
			t.Errorf("MasterJoinAddr(%s) = %q, want none", line, got)
		}
	}
	for _, line := range []string{"--headless --master-addr 198.18.0.1", "--headless --port 8000", "--headless --master-addr 198.18.0.1 --port"} {
		if got := MasterURL(strings.Fields(line)); got != "" {
			t.Errorf("MasterURL(%s) = %q, want none", line, got)
		}
	}
	for value, want := range map[string]int{"1": 0, "2": 2, "3": 3, "x": 0} {
		if got := NNodes([]string{"--nnodes", value}); got != want {
			t.Errorf("NNodes(%s) = %d, want %d", value, got, want)
		}
	}
}

// Only a 2xx answer counts, whatever its body says.
func TestAnErrorAnswerIsNotHealthy(t *testing.T) {
	t.Parallel()
	for status, want := range map[int]bool{200: true, 299: true, 300: false, 404: false, 503: false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"status":"ok","data":[{"id":"m"}]}`))
		}))
		for _, kind := range []Kind{KindVLLM, KindLlamaCpp} {
			if got := Healthy(t.Context(), kind, srv.URL); got != want {
				t.Errorf("%s answering %d: healthy = %v, want %v", kind, status, got, want)
			}
		}
		srv.Close()
	}
}

func TestListenAddr(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"http://198.18.0.1:8081": "198.18.0.1:8081",
		"http://engine":          "engine:80",
		"https://engine":         "engine:443",
		"http://:8081":           "127.0.0.1:8081",
		"":                       "127.0.0.1:8000",
		"http://bad host":        "127.0.0.1:8000",
	} {
		if got := listenAddr(in); got != want {
			t.Errorf("listenAddr(%q) = %q, want %q", in, got, want)
		}
	}
}

// A master whose torch store is not open yet has not started, however many
// workers are online.
func TestAMasterWithoutItsStoreHasNotStarted(t *testing.T) {
	t.Parallel()
	args := []string{"--nnodes", "2", "--node-rank", "0", "--master-addr", "127.0.0.1", "--master-port", "1"}
	if got := MasterState(t.Context(), KindVLLM, "http://127.0.0.1:1", args, 1); got != "not started" {
		t.Errorf("MasterState = %q, want not started", got)
	}
}

// The wait looks at once, then every interval; an interval of 0 is 2 seconds.
func TestTheWaitPollsAtItsInterval(t *testing.T) {
	for interval, want := range map[time.Duration]time.Duration{0: 4 * time.Second, 10 * time.Millisecond: 20 * time.Millisecond} {
		synctest.Test(t, func(t *testing.T) {
			looks, start := 0, time.Now()
			err := waitUntil(t.Context(), "the engine", interval, nil, func() bool { looks++; return looks == 3 })
			if took := time.Since(start); err != nil || took != want {
				t.Errorf("interval %v: ready after %v, %v; want %v", interval, took, err, want)
			}
		})
	}
}

// An engine that exits ends the wait: its error is passed on, and a clean exit
// is an error too.
func TestAnEngineThatExitsEndsTheWait(t *testing.T) {
	t.Parallel()
	crash := errors.New("exit status 1")
	never := func() bool { return false }
	exited := make(chan error, 1)
	exited <- crash
	if err := waitUntil(t.Context(), "the engine", time.Hour, exited, never); !errors.Is(err, crash) {
		t.Errorf("after a crash: %v, want %v", err, crash)
	}
	exited <- nil
	if err := waitUntil(t.Context(), "the engine", time.Hour, exited, never); err == nil || err.Error() != "process exited before the engine was ready" {
		t.Errorf("after a clean exit: %v", err)
	}
}

func TestTheTimeLimits(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ got, want time.Duration }{
		"health probe":    {probeTimeout, 3 * time.Second},
		"start":           {DefaultStartTimeout, 10 * time.Minute},
		"first download":  {DefaultDownloadTimeout, 2 * time.Hour},
		"engine download": {downloadClient.Timeout, 30 * time.Minute},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: %v, want %v", name, tc.got, tc.want)
		}
	}
}
