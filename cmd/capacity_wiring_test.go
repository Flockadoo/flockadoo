package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/benchmark"
	"github.com/Flockadoo/flockadoo/pkg/gpu"
	"github.com/Flockadoo/flockadoo/pkg/health"
	"github.com/Flockadoo/flockadoo/pkg/llm"
	"github.com/Flockadoo/flockadoo/pkg/server"
	"github.com/Flockadoo/flockadoo/pkg/verify"
)

// machine is an engine serving "m" and the platform, both in memory.
type machine struct {
	cfg *config.Config
	gpu *gpu.Monitor
	// catalog is the platform's row for "m", less its name; "" for no row.
	catalog string
	// failing makes the engine refuse the benchmark's requests.
	failing bool
	// evicts makes the engine count 2 evictions once two requests run at once.
	evicts bool

	mu     sync.Mutex
	events []string // benchmark, thinking, capabilities: in order
	calls  int
}

func (m *machine) record(what string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, what)
}

func (m *machine) count(what string) (n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.events {
		if e == what {
			n++
		}
	}
	return n
}

func (m *machine) call() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
}

func (m *machine) serveEngine(w http.ResponseWriter, r *http.Request) {
	m.call()
	var body struct {
		Stream bool   `json:"stream"`
		Effort string `json:"reasoning_effort"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	switch {
	case r.URL.Path == "/v1/models":
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"m","max_model_len":8192}]}`))
	case r.URL.Path == "/version":
		_, _ = w.Write([]byte(`{"version":"0.34.0"}`))
	case r.URL.Path == "/metrics" && m.evicts:
		evictions := 5
		if m.count("benchmark") > 1 {
			evictions = 7
		}
		_, _ = fmt.Fprintf(w, "vllm:num_preemptions_total{model_name=\"m\"} %d\n", evictions)
	case r.URL.Path == "/v1/embeddings" || body.Stream:
		m.record("benchmark")
		if m.failing {
			http.Error(w, "no", http.StatusInternalServerError)
			return
		}
		time.Sleep(100 * time.Millisecond)
		if !body.Stream {
			_, _ = w.Write([]byte(`{"data":[{"embedding":[0.1,0.2]}]}`))
			return
		}
		_, _ = w.Write([]byte(strings.Repeat(`data: {"choices":[{"delta":{"content":"x"}}]}`+"\n\n", 40) + "data: [DONE]\n\n"))
	case r.URL.Path == "/v1/chat/completions":
		if body.Effort != "" {
			m.record("thinking")
		}
		// Passes every capability check.
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true,\"name\":\"x\"}","reasoning":"hm",` +
			`"tool_calls":[{"function":{"name":"get_current_weather"}}]},"logprobs":{"content":[{}]}}]}`))
	}
}

func (m *machine) servePlatform(w http.ResponseWriter, r *http.Request) {
	m.call()
	switch r.URL.Path {
	case "/api/models/approved-builds":
		rows := ""
		if m.catalog != "" {
			rows = `{"id":"e1","alias":"m","service_type":"vllm","is_active":true` + m.catalog + `}`
		}
		_, _ = w.Write([]byte(`{"object":"list","data":[` + rows + `]}`))
	case "/api/provider/capabilities/deployment":
		_, _ = w.Write([]byte(`{"revision":1}`))
	case "/api/provider/capabilities":
		m.record("capabilities")
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// ran is what a machine was doing a minute after its start.
type ran struct {
	limit    int32                // requests at once
	saved    benchmark.Result     // benchmark.json, empty when there is none
	reported *health.HealthReport // what a health report would say
}

// run starts the machine's reporters, waits a minute on a fake clock and
// stops them.
func (m *machine) run(t *testing.T) ran {
	t.Helper()
	emptyHome(t)
	m.cfg.Provider.URL = serveInMemory(t, m.servePlatform)
	m.cfg.Provider.LLMURL = serveInMemory(t, m.serveEngine)
	m.cfg.Provider.APIKey = "test-key"
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	var got ran
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		client := llm.NewClient(m.cfg.PlatformType(), m.cfg.Provider.LLMURL, 30*time.Second)
		catalog := verify.NewCatalog(m.cfg.Provider.URL, "vllm", "")
		if err := catalog.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
		m.calls = 0
		reporter := health.NewReporter(m.cfg, m.gpu, client)
		srv := server.CreateServer(ctx, m.cfg, m.gpu, reporter, nil)
		startCapacity(ctx, m.cfg, configPath, m.cfg.Provider.LLMURL, client, m.gpu, catalog, srv, reporter, 0.8)
		time.Sleep(time.Minute)
		synctest.Wait()
		_, got.limit, _ = srv.SlotSnapshot()
		cancel()
		synctest.Wait()
		var err error
		if got.reported, err = reporter.GetHealthReport(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
	if raw, err := os.ReadFile(filepath.Join(filepath.Dir(configPath), "benchmark.json")); err == nil {
		if err := json.Unmarshal(raw, &got.saved); err != nil {
			t.Fatal(err)
		}
	}
	return got
}

func vllmConfig() *config.Config {
	cfg := config.Defaults()
	cfg.Provider.Model = "m"
	return cfg
}

// A vLLM with no limit in its config is measured. The limit it is given, the
// file the next start reads and the health report all carry the result. An
// engine that counts no evictions had none.
func TestAStartMeasuresTheLimit(t *testing.T) {
	m := &machine{cfg: vllmConfig()}
	got := m.run(t)
	if n := m.count("benchmark"); got.limit != 16 || n != 1+2+4+8+16 {
		t.Errorf("limit %d after %d benchmark requests, want 16 after 31", got.limit, n)
	}
	if got.saved.Concurrency != 16 || got.saved.MemoryShare != 0.8 || got.saved.GPUBusy {
		t.Errorf("saved %+v, want 16 measured at a share of 0.8 on a free GPU", got.saved)
	}
	for _, l := range got.saved.Levels {
		if l.Preemptions != 0 {
			t.Errorf("level %d has %d evictions", l.N, l.Preemptions)
		}
	}
	if b := got.reported.Benchmark; b == nil || b.Concurrency != 16 {
		t.Errorf("the health report says %+v, want 16", b)
	}
	if m.count("capabilities") == 0 || m.count("thinking") != 0 {
		t.Errorf("%d capability reports and %d questions to think, want one and none", m.count("capabilities"), m.count("thinking"))
	}
}

// Only a model the catalog gives a reasoning parser is asked to think.
func TestAReasoningModelIsAskedToThink(t *testing.T) {
	m := &machine{cfg: vllmConfig()}
	m.cfg.Provider.ReasoningParser = "qwen3"
	m.run(t)
	if n := m.count("thinking"); n != 1 {
		t.Errorf("asked to think %d times, want once", n)
	}
}

// Evictions at a level reach the benchmark, and stop it.
func TestEvictionsLimitTheEngine(t *testing.T) {
	m := &machine{cfg: vllmConfig(), evicts: true}
	got := m.run(t)
	var evictions []int
	for _, l := range got.saved.Levels {
		evictions = append(evictions, l.Preemptions)
	}
	if got.limit != 1 || !slices.Equal(evictions, []int{0, 2}) {
		t.Errorf("limit %d with evictions %v, want 1 with 0 and 2", got.limit, evictions)
	}
}

// A limit in the config is used as it is, with no benchmark. The capability
// checks still run.
func TestALimitInTheConfigIsNotMeasured(t *testing.T) {
	m := &machine{cfg: vllmConfig()}
	limit := 3
	m.cfg.Server.MaxConcurrentInference = &limit
	got := m.run(t)
	if n := m.count("benchmark"); got.limit != 3 || n != 0 || got.saved.Concurrency != 0 {
		t.Errorf("limit %d after %d benchmark requests (saved %+v), want 3 and no benchmark", got.limit, n, got.saved)
	}
	if m.count("capabilities") == 0 {
		t.Error("no capability report")
	}
}

// When the benchmark fails, the limit is the catalog's, or 4 without one.
func TestAFailedBenchmarkUsesTheCatalogsLimit(t *testing.T) {
	for catalog, want := range map[string]int32{
		`,"recommended_concurrency":6`: 6,
		`,"recommended_concurrency":0`: 4,
		`,"display_name":"M"`:          4,
		"":                             4,
	} {
		m := &machine{cfg: vllmConfig(), failing: true, catalog: catalog}
		if got := m.run(t); got.limit != want {
			t.Errorf("catalog row %q: limit %d, want %d", catalog, got.limit, want)
		}
	}
}

// An embedding model is measured with embeddings. Its report needs no check,
// but still waits until the benchmark is done with the engine.
func TestAnEmbeddingModelIsReportedAfterItsBenchmark(t *testing.T) {
	m := &machine{cfg: vllmConfig()}
	m.cfg.Provider.Task = "embedding"
	got := m.run(t)
	if got.limit != 16 {
		t.Errorf("limit %d, want 16", got.limit)
	}
	first := slices.Index(m.events, "capabilities")
	if first != 1+2+4+8+16 {
		t.Errorf("the capability report came after %d benchmark requests, want after all 31", first)
	}
}

// A flock worker serves through its master: it measures and reports nothing.
func TestAWorkerStartsNoReporters(t *testing.T) {
	m := &machine{cfg: vllmConfig()}
	m.cfg.Provider.FlockRole = "worker"
	m.cfg.Provider.URL, m.cfg.Provider.LLMURL = serveInMemory(t, m.servePlatform), serveInMemory(t, m.serveEngine)
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		client := llm.NewClient("vllm", m.cfg.Provider.LLMURL, 30*time.Second)
		reporter := health.NewReporter(m.cfg, nil, client)
		srv := server.CreateServer(ctx, m.cfg, nil, reporter, nil)
		startCapacity(ctx, m.cfg, filepath.Join(t.TempDir(), "config.yaml"), m.cfg.Provider.LLMURL, client, nil, verify.NewCatalog(m.cfg.Provider.URL, "vllm", ""), srv, reporter, 0)
		time.Sleep(time.Minute)
	})
	if m.calls != 0 {
		t.Errorf("a worker made %d calls", m.calls)
	}
}
