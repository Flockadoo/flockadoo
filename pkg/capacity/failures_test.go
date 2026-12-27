package capacity

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Flockadoo/flockadoo/pkg/llm"
	"github.com/Flockadoo/flockadoo/pkg/logger"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// senderTo reports an idle machine through transport, without a network.
func senderTo(engine llm.Client, transport roundTripFunc) *Sender {
	s := NewSender("http://node.test", "k", func() (int32, int32, bool) { return 0, 1, true }, engine)
	s.client = &http.Client{Transport: transport}
	return s
}

func answer(status int) roundTripFunc {
	return func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Status: http.StatusText(status), Body: http.NoBody}, nil
	}
}

// The drain waits for its last report: it must learn whether the server took it.
func TestFlushSaysWhetherTheServerTookTheReport(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusNoContent} {
		if err := senderTo(nil, answer(status)).Flush(t.Context()); err != nil {
			t.Errorf("%d: %v, want no error", status, err)
		}
	}
	for _, status := range []int{http.StatusUnauthorized, http.StatusInternalServerError} {
		if err := senderTo(nil, answer(status)).Flush(t.Context()); err == nil || !strings.Contains(err.Error(), http.StatusText(status)) {
			t.Errorf("%d: %v, want a rejection that names it", status, err)
		}
	}
	unreachable := errors.New("unreachable")
	err := senderTo(nil, func(*http.Request) (*http.Response, error) { return nil, unreachable }).Flush(t.Context())
	if !errors.Is(err, unreachable) {
		t.Errorf("err = %v, want %v", err, unreachable)
	}
}

func TestOnlyAFailedReportIsLogged(t *testing.T) {
	for status, want := range map[int]int{http.StatusNoContent: 0, http.StatusInternalServerError: 1} {
		core, logs := observer.New(zapcore.DebugLevel)
		logger.SetDefaultLogger(&logger.Logger{Logger: zap.New(core)})
		t.Cleanup(func() { logger.SetDefaultLogger(&logger.Logger{Logger: zap.NewNop()}) })
		senderTo(nil, answer(status)).send(t.Context())
		if got := logs.FilterMessage("capacity post failed").Len(); got != want {
			t.Errorf("%d: %d failures logged, want %d", status, got, want)
		}
	}
}

// hungEngine never answers.
type hungEngine struct{ llm.Client }

func (hungEngine) EngineCapacity(ctx context.Context) (llm.EngineCapacity, error) {
	<-ctx.Done()
	return llm.EngineCapacity{}, ctx.Err()
}

// A hung engine gets two seconds; then the report goes without its figures.
func TestAHungEngineDoesNotHoldUpTheReport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var after time.Duration
		var body map[string]any
		s := senderTo(hungEngine{}, func(r *http.Request) (*http.Response, error) {
			after = time.Since(start)
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			return answer(http.StatusNoContent)(r)
		})
		if err := s.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		if after != 2*time.Second {
			t.Errorf("the report went after %v, want 2s", after)
		}
		if _, ok := body["engine_waiting"]; ok || body["max_inflight"] != 1.0 {
			t.Errorf("body = %v, want the slots without engine_waiting", body)
		}
	})
}
