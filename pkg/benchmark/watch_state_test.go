package benchmark

import (
	"context"
	"net/http"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Flockadoo/flockadoo/pkg/logger"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// watched is what a watcher did.
type watched struct {
	engine  memoryEngine
	applied []int
	notes   []string
	results []Result
}

// memoryWatcher is a watcher of an idle, ready embedding engine that gives
// each request the same answer. Run it inside synctest: no test waits.
func memoryWatcher(t *testing.T, answer []part) (*Watcher, *watched) {
	t.Helper()
	got := &watched{engine: memoryEngine{answer: func(int32) []part { return answer }}}
	return &Watcher{
		ConfigPath:  filepath.Join(t.TempDir(), "config.yaml"),
		EngineURL:   "http://engine",
		Model:       "m",
		Embedding:   true,
		client:      &http.Client{Transport: &got.engine},
		Ready:       func() bool { return true },
		Fingerprint: func() string { return "fp" },
		Inflight:    func() int32 { return 0 },
		Apply:       func(n int) { got.applied = append(got.applied, n) },
		Note:        func(s string) { got.notes = append(got.notes, s) },
		Record:      func(r Result) { got.results = append(got.results, r) },
	}, got
}

// The dashboard follows the climb level by level. An idle engine is not said
// to be waiting for requests.
func TestEachLevelIsNoted(t *testing.T) {
	w, got := memoryWatcher(t, embedded(100*time.Millisecond))
	synctest.Test(t, func(t *testing.T) { w.step(t.Context()) })
	want := []string{
		"benchmarking (1/5)", "benchmarking (2/5)", "benchmarking (3/5)", "benchmarking (4/5)", "benchmarking (5/5)",
		"verified for 16 concurrent",
	}
	if !slices.Equal(got.notes, want) {
		t.Errorf("notes = %q, want %q", got.notes, want)
	}
}

// The engine counts evictions since it started. A level is charged with the
// ones that happened while it ran, and one is enough to stop the climb. A
// count that went down is an engine that restarted, not a negative number.
func TestALevelIsChargedWithItsOwnEvictions(t *testing.T) {
	for name, tc := range map[string]struct {
		counts []int64 // before and after each level
		want   []int
	}{
		"evictions at 2 concurrent": {[]int64{5, 5, 5, 7}, []int{0, 2}},
		"the count started again":   {[]int64{5, 0, 0, 1}, []int{0, 1}},
	} {
		t.Run(name, func(t *testing.T) {
			w, got := memoryWatcher(t, embedded(100*time.Millisecond))
			counts := tc.counts
			w.Preemptions = func(context.Context) int64 {
				if len(counts) == 0 {
					t.Error("the climb went on after the evictions")
					return 0
				}
				n := counts[0]
				counts = counts[1:]
				return n
			}
			synctest.Test(t, func(t *testing.T) { w.step(t.Context()) })
			if !slices.Equal(got.applied, []int{1}) {
				t.Errorf("applied %v, want 1: 2 concurrent evicted requests", got.applied)
			}
			if len(got.results) != 1 {
				t.Fatalf("recorded %d results, want 1", len(got.results))
			}
			var evictions []int
			for _, l := range got.results[0].Levels {
				evictions = append(evictions, l.Preemptions)
			}
			if !slices.Equal(evictions, tc.want) {
				t.Errorf("evictions per level = %v, want %v", evictions, tc.want)
			}
		})
	}
}

// One request at a time that answers too slowly is still a measurement: the
// limit is 1, not the catalog's number, and it is kept for the next start.
func TestAnEngineTooSlowForOneRequestIsMeasuredAtOne(t *testing.T) {
	w, got := memoryWatcher(t, embedded(4*time.Second))
	w.Recommended = func() int { return 6 }
	synctest.Test(t, func(t *testing.T) { w.step(t.Context()) })
	if !slices.Equal(got.applied, []int{1}) {
		t.Errorf("applied %v, want 1", got.applied)
	}
	if saved, ok := load(w.ConfigPath); !ok || saved.Concurrency != 1 || saved.Fallback {
		t.Errorf("saved %+v (found %v), want a measured 1", saved, ok)
	}
}

// When nothing could be measured, the catalog's number is used, and 4 when
// the catalog has none.
func TestTheFallbackIsTheCatalogsNumber(t *testing.T) {
	for recommended, want := range map[int]int{6: 6, 1: 1, 0: 4} {
		w, got := memoryWatcher(t, nil)
		w.Recommended = func() int { return recommended }
		synctest.Test(t, func(t *testing.T) { w.step(t.Context()) })
		if !slices.Equal(got.applied, []int{want}) {
			t.Errorf("catalog says %d: applied %v, want %d", recommended, got.applied, want)
		}
	}
}

// A saved result is used again only for the deployment it was measured on,
// and only when it holds a limit.
func TestWhichSavedResultIsUsedAgain(t *testing.T) {
	for name, tc := range map[string]struct {
		saved Result
		now   string
		reuse bool
	}{
		"the same deployment": {Result{Fingerprint: "fp", Concurrency: 8}, "fp", true},
		"another deployment":  {Result{Fingerprint: "old", Concurrency: 8}, "fp", false},
		"an unknown one":      {Result{Concurrency: 8}, "", false},
		"no limit in it":      {Result{Fingerprint: "fp"}, "fp", false},
	} {
		t.Run(name, func(t *testing.T) {
			w, got := memoryWatcher(t, embedded(100*time.Millisecond))
			w.Fingerprint = func() string { return tc.now }
			tc.saved.Method = countMethod
			if err := save(w.ConfigPath, tc.saved); err != nil {
				t.Fatal(err)
			}
			synctest.Test(t, func(t *testing.T) { w.step(t.Context()) })
			want := 16
			if tc.reuse {
				want = 8
			}
			if !slices.Equal(got.applied, []int{want}) || (got.engine.requests.Load() == 0) != tc.reuse {
				t.Errorf("applied %v after %d requests, want %d (used again: %v)", got.applied, got.engine.requests.Load(), want, tc.reuse)
			}
		})
	}
}

// An engine that is not ready is left alone. The limit is applied once when it
// is ready, and once more each time it comes back.
func TestTheLimitIsAppliedEachTimeTheEngineIsReady(t *testing.T) {
	w, got := memoryWatcher(t, embedded(100*time.Millisecond))
	ready := false
	w.Ready = func() bool { return ready }
	synctest.Test(t, func(t *testing.T) {
		for i, step := range []struct {
			ready   bool
			applied int
		}{{false, 0}, {true, 1}, {true, 1}, {false, 1}, {true, 2}} {
			ready = step.ready
			w.step(t.Context())
			if len(got.applied) != step.applied {
				t.Fatalf("step %d (ready %v): applied %v, want %d times", i, ready, got.applied, step.applied)
			}
		}
	})
}

// A result that cannot be saved still sets the limit, and the log says why the
// next start measures again. A saved one leaves no warning.
func TestAResultThatCannotBeSavedIsLogged(t *testing.T) {
	core, logs := observer.New(zapcore.WarnLevel)
	logger.SetDefaultLogger(&logger.Logger{Logger: zap.New(core)})
	t.Cleanup(func() { logger.SetDefaultLogger(&logger.Logger{Logger: zap.NewNop()}) })

	w, _ := memoryWatcher(t, embedded(100*time.Millisecond))
	synctest.Test(t, func(t *testing.T) { w.step(t.Context()) })
	if logs.Len() != 0 {
		t.Errorf("a saved result logged %v", logs.All())
	}

	w, got := memoryWatcher(t, embedded(100*time.Millisecond))
	w.ConfigPath = filepath.Join(t.TempDir(), "missing", "config.yaml")
	synctest.Test(t, func(t *testing.T) { w.step(t.Context()) })
	if n := logs.FilterMessage("could not save benchmark").Len(); n != 1 {
		t.Errorf("%d warnings that the result was not saved, want 1", n)
	}
	if !slices.Equal(got.applied, []int{16}) {
		t.Errorf("applied %v, want 16", got.applied)
	}
}

// The loop closes the gate before it first looks at the engine, so no request
// is admitted without a limit. Then it looks every 5 seconds until it is
// stopped. A benchmark request may take 3 minutes.
func TestTheLoopLooksEveryFiveSeconds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var closed, stopped bool
		var looks atomic.Int32
		w := &Watcher{
			ConfigPath: filepath.Join(t.TempDir(), "config.yaml"),
			Gate:       func(c bool) { closed = c },
			Ready: func() bool {
				if !closed {
					t.Error("looked at the engine with the gate open")
				}
				looks.Add(1)
				return false
			},
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			w.Loop(ctx)
			stopped = true
		}()
		expect := func(when string, want int32) {
			t.Helper()
			synctest.Wait()
			if n := looks.Load(); n != want {
				t.Fatalf("%s: looked %d times, want %d", when, n, want)
			}
		}
		expect("at the start", 1)
		time.Sleep(5*time.Second - time.Nanosecond)
		expect("just before 5s", 1)
		time.Sleep(time.Nanosecond)
		expect("at 5s", 2)
		time.Sleep(5 * time.Second)
		expect("at 10s", 3)
		cancel()
		synctest.Wait()
		if !stopped {
			t.Error("the loop did not stop")
		}
		if w.client.Timeout != 3*time.Minute {
			t.Errorf("a benchmark request may take %v, want 3m", w.client.Timeout)
		}
	})
}
