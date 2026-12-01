package server

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/Flockadoo/flockadoo/internal/relay"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/health"
	"github.com/Flockadoo/flockadoo/pkg/llm"
)

func TestHandleDashboard(t *testing.T) {
	s := newTestServer("http://unused", &fakeLLM{})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	s.handleDashboard(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("content-type = %q", ct)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "/api/status") {
		t.Fatal("dashboard html should poll /api/status")
	}
	if strings.Contains(body, "Errors:") {
		t.Fatal("dashboard still renders an Errors section")
	}
}

func TestHandleStatusMasksAPIKey(t *testing.T) {
	s := newTestServer("http://unused", &fakeLLM{})
	s.config.Provider.APIKey = "sk-abcdefghijklmnop"
	s.config.Provider.Engine = "vllm"
	s.config.Provider.LLMURL = "http://127.0.0.1:8000"
	s.healthReporter = health.NewReporter(s.config, nil, &fakeLLM{})

	req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	rec := httptest.NewRecorder()
	s.handleStatus(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	var snap StatusSnapshot
	if err := json.NewDecoder(rec.Body).Decode(&snap); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if snap.SessionStatus != "online" {
		t.Fatalf("session = %q", snap.SessionStatus)
	}
	if snap.ProviderType != "vllm" {
		t.Fatalf("provider_type = %q", snap.ProviderType)
	}
	if strings.Contains(snap.ProviderAPIKey, "efgh") || snap.ProviderAPIKey == s.config.Provider.APIKey {
		t.Fatalf("api key not masked: %q", snap.ProviderAPIKey)
	}
	if snap.LastHealthUpdate != "Never" {
		t.Fatalf("last_health_update = %q", snap.LastHealthUpdate)
	}
}

func TestSessionStatusWhileBenchmarking(t *testing.T) {
	s := newTestServer("http://unused", &fakeLLM{})
	s.SetBenchmarking(true)
	s.SetEngineNote("benchmarking (1/5)")
	snap := s.snapshot(context.Background())
	if snap.SessionStatus != "benchmarking" {
		t.Fatalf("session = %q", snap.SessionStatus)
	}
	if snap.EngineNote != "benchmarking (1/5)" {
		t.Fatalf("note = %q", snap.EngineNote)
	}
	s.SetBenchmarking(false)
	if s.snapshot(context.Background()).SessionStatus != "online" {
		t.Fatal("session should return to online")
	}
}

// The console drew every session status but "benchmarking" in green, so an
// engine that was down looked healthy. It is red; the other colours stay.
func TestTheConsoleDrawsTheSessionStatusInItsColour(t *testing.T) {
	const red, green, yellow = "\033[1;31m", "\033[1;32m", "\033[1;33m"
	cases := []struct {
		name  string
		setUp func(s *Server)
		want  string
	}{
		{"engine down", func(s *Server) { s.setEngineDown(true) }, red + "engine down"},
		{"engine down during a benchmark", func(s *Server) { s.SetBenchmarking(true); s.setEngineDown(true) }, red + "engine down"},
		{"online", func(*Server) {}, green + "online"},
		{"the engine is back", func(s *Server) { s.setEngineDown(true); s.setEngineDown(false) }, green + "online"},
		{"benchmarking", func(s *Server) { s.SetBenchmarking(true) }, yellow + "benchmarking"},
		{"draining", func(s *Server) { s.setClosed(func() { s.draining = true }) }, green + "draining"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer("http://unused", &fakeLLM{})
			tc.setUp(s)
			want := "Session Status                \033[0m" + tc.want + "\033[0m\n"
			if console := consoleOutput(t, s); !strings.Contains(console, want) {
				t.Errorf("the console has no %q:\n%q", want, console)
			}
		})
	}
}

// The dashboard draws the session status in the console's colours.
func TestTheDashboardDrawsTheSessionStatusInItsColour(t *testing.T) {
	page := dashboardPage(t)
	for _, want := range []string{
		`row("Session Status", esc(s.session_status || "online"), sessionCls(s.session_status))`,
		`if (status === "engine down") return "bad";`,
		`if (status === "benchmarking") return "warn";`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the dashboard has no %s", want)
		}
	}
}

// The title line of each banner was two characters wider than its borders, so
// its right-hand edge stuck out of the box.
func TestTheConsoleBannersAreAsWideAsTheirBorders(t *testing.T) {
	s := newTestServer("http://unused", &fakeLLM{})
	// The codes that clear the screen share the first border's line.
	frame := strings.TrimPrefix(consoleOutput(t, s), "\033[H\033[2J")
	lines := strings.Split(ansi.ReplaceAllString(frame, ""), "\n")
	for _, title := range []string{"FLOCKADOO PROVIDER CLIENT", "FLOCK STATUS", "GPU INFORMATION"} {
		t.Run(title, func(t *testing.T) {
			at := slices.IndexFunc(lines, func(l string) bool {
				return strings.HasPrefix(l, "║") && strings.Contains(l, title)
			})
			if at < 1 || at+1 >= len(lines) {
				t.Fatalf("the console has no %s banner:\n%s", title, strings.Join(lines, "\n"))
			}
			top, middle, bottom := []rune(lines[at-1]), []rune(lines[at]), []rune(lines[at+1])
			if len(middle) != len(top) || len(middle) != len(bottom) {
				t.Errorf("widths: top %d, title %d, bottom %d; want them equal", len(top), len(middle), len(bottom))
			}
		})
	}
}

func TestCapabilitiesStayOnline(t *testing.T) {
	s := newTestServer("http://unused", &fakeLLM{})
	s.SetCapabilities("testing - 2/5 checked (still serving requests)")
	snap := s.snapshot(context.Background())
	if snap.SessionStatus != "online" {
		t.Fatalf("session = %q", snap.SessionStatus)
	}
	if snap.CapabilityLine != "testing - 2/5 checked (still serving requests)" {
		t.Fatalf("line = %q", snap.CapabilityLine)
	}
}

func TestWorkerStatusUsesMasterURL(t *testing.T) {
	s := newTestServer("http://unused", &fakeLLM{})
	s.config.Provider.FlockRole = "worker"
	s.config.Provider.NodeToken = "node-token"
	s.config.Provider.LLMURL = "http://198.18.0.2:8000"
	s.config.Provider.EngineArgs = []string{"--headless", "--master-addr", "198.18.0.1", "--port", "8000"}

	if got := s.snapshot(context.Background()).LLMURL; got != "http://198.18.0.1:8000" {
		t.Fatalf("llm_url = %q", got)
	}
}

func TestRecentRequestsAreInferenceOnly(t *testing.T) {
	s := newTestServer("http://unused", &fakeLLM{})
	rec := httptest.NewRecorder()
	s.handleBusy(rec, httptest.NewRequest(http.MethodGet, "/api/busy", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("busy status = %d", rec.Code)
	}
	if len(s.snapshot(context.Background()).RecentRequests) != 0 {
		t.Fatalf("busy request logged: %+v", s.snapshot(context.Background()).RecentRequests)
	}

	s.logRequest(http.MethodPost, "/v1/chat/completions", http.StatusOK, relay.Completed, time.Now())
	st := httptest.NewRecorder()
	s.handleStatus(st, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if strings.Contains(st.Body.String(), `"errors"`) {
		t.Fatalf("status includes errors: %s", st.Body.String())
	}
	var snap StatusSnapshot
	if err := json.Unmarshal(st.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.RecentRequests) != 1 || snap.RecentRequests[0].Path != "/v1/chat/completions" {
		t.Fatalf("recent = %+v", snap.RecentRequests)
	}
}

// versionedEngine serves one model and reports its release, as a running
// vLLM or vLLM Metal does.
type versionedEngine struct {
	fakeLLM
	version string
}

func (e *versionedEngine) ListModels(context.Context) (*llm.ListModelsResponse, error) {
	return &llm.ListModelsResponse{Models: []llm.Model{{ID: "Qwen/Qwen2.5-3B-Instruct"}}}, nil
}

func (e *versionedEngine) EngineVersion(context.Context, bool) string { return e.version }

// engineServer is a server whose health reporter has just reported on a
// running vLLM Metal of the given release.
func engineServer(t *testing.T, eng *versionedEngine) *Server {
	t.Helper()
	s := newTestServer("http://unused", eng)
	s.config.Provider.Engine = "vllm-metal"
	s.healthReporter = health.NewReporter(s.config, nil, eng)
	if _, err := s.healthReporter.GetHealthReport(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

// statusJSON is /api/status as the browser dashboard reads it.
func statusJSON(t *testing.T, s *Server) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handleStatus(rec, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// consoleOutput is what the terminal console draws.
func consoleOutput(t *testing.T, s *Server) string {
	t.Helper()
	var out bytes.Buffer
	s.console = &out
	if s.ctx == nil {
		s.ctx = context.Background()
	}
	s.redrawConsole()
	return out.String()
}

// An engine too old to serve is refused (the report carries no models and the
// server marks the flock unhealthy). The console and the status API say so and
// why, instead of showing the session online and the model approved.
func TestTheStatusSaysWhyTheEngineIsNotServing(t *testing.T) {
	s := engineServer(t, &versionedEngine{version: "0.28.0"})

	reason, _ := statusJSON(t, s)["not_serving"].(string)
	for _, want := range []string{"vLLM Metal 0.28.0", "0.30.0 or newer", "flockadoo setup"} {
		if !strings.Contains(reason, want) {
			t.Errorf("/api/status not_serving = %q, want it to contain %q", reason, want)
		}
	}

	console := consoleOutput(t, s)
	if !strings.Contains(console, "Not serving") || !strings.Contains(console, "vLLM Metal 0.28.0") {
		t.Errorf("the console does not say the engine is not serving:\n%s", console)
	}
}

// A supported engine shows no refusal, and one that is upgraded while the
// client runs clears the refusal it showed.
func TestASupportedEngineShowsNoRefusal(t *testing.T) {
	eng := &versionedEngine{version: "0.28.0"}
	s := engineServer(t, eng)
	eng.version = "0.33.0"
	if _, err := s.healthReporter.GetHealthReport(context.Background()); err != nil {
		t.Fatal(err)
	}

	if reason, ok := statusJSON(t, s)["not_serving"]; ok {
		t.Fatalf("/api/status not_serving = %q for a supported engine", reason)
	}
	if console := consoleOutput(t, s); strings.Contains(console, "Not serving") {
		t.Fatalf("the console says not serving for a supported engine:\n%s", console)
	}
}

// The browser dashboard draws the refusal from /api/status.
func TestTheDashboardShowsTheEngineRefusal(t *testing.T) {
	rec := httptest.NewRecorder()
	newTestServer("http://unused", &fakeLLM{}).handleDashboard(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(rec.Body.String(), "s.not_serving") {
		t.Fatal("the dashboard does not render not_serving")
	}
}

func TestStopWithoutStartDoesNotPanic(t *testing.T) {
	s := &Server{}
	if err := s.Stop(context.Background()); err != nil {
		t.Fatalf("Stop on unstarted server: %v", err)
	}
}

func TestStartReturnsListenError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	port := ln.Addr().(*net.TCPAddr).Port

	cfg := &config.Config{}
	cfg.Server.Host = "127.0.0.1"
	cfg.Server.Port = port
	cfg.Server.RequestTimeoutSeconds = 5
	s := &Server{config: cfg, ctx: context.Background()}
	if err := s.Start(); err == nil {
		t.Fatal("expected listen error when port is already taken")
	}
}
