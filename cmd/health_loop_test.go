package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/health"
	"github.com/Flockadoo/flockadoo/pkg/llm"
	"github.com/Flockadoo/flockadoo/pkg/server"
	"go.uber.org/zap/zapcore"
)

// A report goes out at once and then every 3 minutes. After a 426 the next one
// waits 30 minutes, and the interval is 3 minutes again once one is accepted.
// Every failure is logged, except that a 426 is logged once until a report is
// accepted.
func TestWhenHealthReportsAreSent(t *testing.T) {
	emptyHome(t)
	logs := observeLogs(t)
	const (
		ok      = http.StatusOK
		down    = http.StatusBadGateway
		upgrade = http.StatusUpgradeRequired
	)
	answers := []int{ok, ok, down, down, upgrade, upgrade, ok, ok, upgrade}
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var sent []int
		cfg := config.Defaults()
		cfg.Provider.URL = serveInMemory(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(answers[min(len(sent), len(answers)-1)])
			sent = append(sent, int(time.Since(start)/time.Minute))
			_, _ = w.Write([]byte(`{}`))
		})
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Minute)
		defer cancel()
		reportHealth(ctx, &server.Server{}, health.NewReporter(cfg, nil, listLLM{}))

		if want := []int{0, 3, 6, 9, 12, 42, 72, 75, 78}; !slices.Equal(sent, want) {
			t.Errorf("sent after %v minutes, want %v", sent, want)
		}
		var failures []string
		for _, e := range logs.FilterLevelExact(zapcore.ErrorLevel).All() {
			if e.Message != "Health report error response" { // the reporter's own line
				failures = append(failures, fmt.Sprintf("%d %s", int(e.Time.Sub(start)/time.Minute), e.Message))
			}
		}
		const failed = " Failed to send health report"
		if want := []string{"6" + failed, "9" + failed, "12" + failed, "78" + failed}; !slices.Equal(failures, want) {
			t.Errorf("logged %q, want %q", failures, want)
		}
	})
}

// failingLLM is an engine whose model list fails with err. It counts how often
// it was asked.
type failingLLM struct {
	llm.Client
	err   error
	asked int
}

func (f *failingLLM) ListModels(context.Context) (*llm.ListModelsResponse, error) {
	f.asked++
	return nil, f.err
}

// A client that is already stopping sends nothing.
func TestAStoppingClientSendsNoHealthReport(t *testing.T) {
	emptyHome(t)
	cfg := config.Defaults()
	cfg.Provider.URL = serveInMemory(t, func(http.ResponseWriter, *http.Request) { t.Error("a report was sent") })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	engine := &failingLLM{err: errors.New("down")}
	reportHealth(ctx, &server.Server{}, health.NewReporter(cfg, nil, engine))
	if engine.asked != 0 {
		t.Error("a report was prepared")
	}
}

// A machine its owner removed from the flock stops reporting.
func TestARemovedMachineStopsReporting(t *testing.T) {
	emptyHome(t)
	logs := observeLogs(t)
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
		defer cancel()
		engine := &failingLLM{err: errors.New("invalid node token")}
		reportHealth(ctx, &server.Server{}, health.NewReporter(config.Defaults(), nil, engine))
		if took := time.Since(start); took != 0 || engine.asked != 1 {
			t.Errorf("went on for %v and prepared %d reports, want one", took, engine.asked)
		}
	})
	if n := logs.FilterMessage("The owner removed this machine from the flock. Re-run setup and paste a new join code.").Len(); n != 1 {
		t.Errorf("the operator was told %d times, want once", n)
	}
}
