package health

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/llm"
	"github.com/Flockadoo/flockadoo/pkg/logger"
	"github.com/Flockadoo/flockadoo/pkg/nodeapi"
	"github.com/Flockadoo/flockadoo/pkg/verify"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func observeLogs(t *testing.T) *observer.ObservedLogs {
	t.Helper()
	core, logs := observer.New(zapcore.DebugLevel)
	logger.SetDefaultLogger(&logger.Logger{Logger: zap.New(core)})
	t.Cleanup(func() { logger.SetDefaultLogger(&logger.Logger{Logger: zap.NewNop()}) })
	return logs
}

func logged(logs *observer.ObservedLogs, message string) int {
	return logs.FilterMessageSnippet(message).Len()
}

// reporterFor is a solo machine reporting to a server that answers every
// request with status and body.
func reporterFor(t *testing.T, status int, body string) *Reporter {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { nodeapi.NoteLatest("") })
	cfg := &config.Config{}
	cfg.Provider.URL = srv.URL
	return NewReporter(cfg, nil, stubLLM{models: &llm.ListModelsResponse{}})
}

// The server counts a machine as gone when its reports stop, so how often they
// go out and how long one may take are part of the agreement.
func TestTheReportsTiming(t *testing.T) {
	if ReportInterval != 3*time.Minute {
		t.Errorf("a report every %v, want 3m", ReportInterval)
	}
	if got := NewReporter(&config.Config{}, nil, nil).client.Timeout; got != 10*time.Second {
		t.Errorf("a report may take %v, want 10s", got)
	}
}

func TestARefusedReportIsAnUpgradeRequired(t *testing.T) {
	r := reporterFor(t, http.StatusUpgradeRequired, `{"error":"client_outdated","min_version":"9.0.0"}`)
	if err := r.SendHealthReport(context.Background()); !nodeapi.IsUpgradeRequired(err) {
		t.Errorf("err = %v, want upgrade required", err)
	}
	if !r.GetLastUpdateTime().IsZero() {
		t.Error("a refused report counts as sent")
	}
}

func TestAFailedReportNamesItsStatus(t *testing.T) {
	r := reporterFor(t, http.StatusInternalServerError, "down")
	err := r.SendHealthReport(context.Background())
	if err == nil || !strings.Contains(err.Error(), "500") || nodeapi.IsUpgradeRequired(err) {
		t.Errorf("err = %v, want a failure naming 500", err)
	}
	if !r.GetLastUpdateTime().IsZero() {
		t.Error("a failed report counts as sent")
	}
}

// The catalog being down does not stop the health report: the server would
// take the machine for gone.
func TestAReportIsSentWithoutTheCatalog(t *testing.T) {
	for _, up := range []bool{true, false} {
		catalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if !up {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"alias":"m1","is_active":true}]}`))
		}))
		t.Cleanup(catalog.Close)
		r := reporterFor(t, http.StatusOK, "")
		r.SetVerifier(verify.NewVerifier(verify.NewCatalog(catalog.URL, "vllm", ""), verify.NewServerClient(catalog.URL, "k"), "vllm", ""))
		logs := observeLogs(t)
		if err := r.SendHealthReport(context.Background()); err != nil {
			t.Errorf("catalog up %v: %v", up, err)
		}
		if r.GetLastUpdateTime().IsZero() {
			t.Errorf("catalog up %v: the report was not sent", up)
		}
		if warned := logged(logs, "Failed to refresh approved model catalog") > 0; warned == up {
			t.Errorf("catalog up %v: warned %v", up, warned)
		}
	}
}

// Five models fit in a push: nothing is left out, so nothing is warned about.
func TestFiveApprovedModelsAreAllAdvertised(t *testing.T) {
	var entries []string
	var models []llm.Model
	for i := range 6 {
		id := fmt.Sprintf("m%d", i+1)
		entries = append(entries, fmt.Sprintf(`{"alias":%q,"is_active":true}`, id))
		models = append(models, llm.Model{ID: id})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[` + strings.Join(entries, ",") + `]}`))
	}))
	t.Cleanup(srv.Close)
	cat := verify.NewCatalog(srv.URL, "vllm", "")
	if err := cat.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	r := NewReporter(&config.Config{}, nil, nil)
	r.SetVerifier(verify.NewVerifier(cat, nil, "vllm", ""))
	for serving, warnings := range map[int]int{5: 0, 6: 1} {
		logs := observeLogs(t)
		if got := r.advertiseModels(models[:serving]); len(got) != 5 {
			t.Errorf("serving %d: %d advertised, want 5", serving, len(got))
		}
		if got := logged(logs, "more approved models than a health push allows"); got != warnings {
			t.Errorf("serving %d: %d warnings, want %d", serving, got, warnings)
		}
	}
}

// A refusal is logged when it starts and when it ends, not at every report.
func TestAnEngineRefusalIsLoggedWhenItChanges(t *testing.T) {
	r := NewReporter(&config.Config{}, nil, nil)
	for i, step := range []struct {
		version          string
		refused, serving int
	}{
		{"0.33.0", 0, 0},
		{"0.29.2", 1, 0},
		{"0.29.2", 0, 0},
		{"0.33.0", 0, 1},
		{"0.33.0", 0, 0},
	} {
		logs := observeLogs(t)
		r.engineRefusal("vllm", step.version)
		if got := logged(logs, "Not serving"); got != step.refused {
			t.Errorf("report %d (%s): %d refusals logged, want %d", i+1, step.version, got, step.refused)
		}
		if got := logged(logs, "supported again"); got != step.serving {
			t.Errorf("report %d (%s): %d recoveries logged, want %d", i+1, step.version, got, step.serving)
		}
	}
}

// A worker whose engine does not answer shows no models, and still reports.
func TestAWorkerWithoutModelsStillReports(t *testing.T) {
	stale := []llm.Model{{ID: "stale"}}
	for name, engine := range map[string]stubLLM{
		"no answer":           {},
		"error and an answer": {models: &llm.ListModelsResponse{Models: stale}, err: context.DeadlineExceeded},
	} {
		r := reporterFor(t, http.StatusOK, "")
		r.config.Provider.FlockRole, r.config.Provider.NodeToken = "worker", "node-token"
		r.llmClient = engine
		r.setDisplayedModels(stale)
		if err := r.SendHealthReport(context.Background()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if got := r.GetDisplayedModels(); got != nil {
			t.Errorf("%s: displays %v, want none", name, got)
		}
	}
}
