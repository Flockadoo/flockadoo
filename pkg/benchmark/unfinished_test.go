package benchmark

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

// A result that was not measured must not be saved: a saved one is reused on
// every later start.
func TestAFallbackIsNotSaved(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "fail", http.StatusInternalServerError)
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "config.yaml")
	applied := 0
	w := &Watcher{ConfigPath: path, EngineURL: srv.URL, Model: "m", client: srv.Client(), Apply: func(n int) { applied = n }}
	w.measure(context.Background(), "fp")
	if applied != 4 {
		t.Fatalf("applied = %d, want the fallback 4 for this run", applied)
	}
	if got, ok := load(path); ok {
		t.Fatalf("the fallback was saved: %+v", got)
	}
}

func TestAnInterruptedMeasurementIsNeitherSavedNorApplied(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		cancel() // the client is stopped while the first level runs
		http.Error(w, "fail", http.StatusInternalServerError)
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "config.yaml")
	applied := 0
	w := &Watcher{ConfigPath: path, EngineURL: srv.URL, Model: "m", client: srv.Client(), Apply: func(n int) { applied = n }}
	w.measure(ctx, "fp")
	if applied != 0 {
		t.Fatalf("applied = %d, want nothing", applied)
	}
	if got, ok := load(path); ok {
		t.Fatalf("an interrupted measurement was saved: %+v", got)
	}
}
