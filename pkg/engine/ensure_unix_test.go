//go:build !windows

package engine

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Flockadoo/flockadoo/internal/config"
)

// startWorld is a saved vLLM whose program writes the file started when it is
// run, and exits. Nothing listens on its URL.
func startWorld(t *testing.T) (cfg *config.Config, started func() bool) {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "started")
	cfg = &config.Config{}
	cfg.Provider.Engine = "vllm"
	cfg.Provider.Model = "org/m"
	cfg.Provider.LLMURL = "http://" + closedPort(t)
	cfg.Provider.EngineBin = program(t, filepath.Join(t.TempDir(), "vllm"),
		"#!/bin/sh\nif [ \"$1\" = --version ]; then echo 0.34.0; exit; fi\n: > '"+marker+"'\nexit 1\n")
	return cfg, func() bool { _, err := os.Stat(marker); return err == nil }
}

// waitStarted waits until the engine wrote its file. It outlives StartAndWait,
// and would otherwise write into the test's folder while that is removed.
func waitStarted(t *testing.T, started func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !started(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the engine was not started")
		}
	}
}

// closedPort is a loopback address nothing listens on.
func closedPort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().String()
}

// listen opens addr until the test ends.
func listen(t *testing.T, addr string) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

func masterArgs(t *testing.T, join string) []string {
	t.Helper()
	host, port, err := net.SplitHostPort(join)
	if err != nil {
		t.Fatal(err)
	}
	return []string{"serve", "org/m", "--nnodes", "2", "--node-rank", "0", "--master-addr", host, "--master-port", port}
}

// serveModels answers /v1/models with a model from the ready-th request on.
func serveModels(t *testing.T, ln net.Listener, ready int32) {
	t.Helper()
	var asked atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if asked.Add(1) < ready {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"org/m"}]}`))
	}))
	_ = srv.Listener.Close()
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)
}

// An engine that already holds the port is waited for, never started twice.
func TestAnEngineAlreadyLoadingIsWaitedFor(t *testing.T) {
	cfg, started := startWorld(t)
	serveModels(t, listen(t, strings.TrimPrefix(cfg.Provider.LLMURL, "http://")), 2)
	if err := StartAndWait(t.Context(), cfg, t.TempDir()); err != nil {
		t.Errorf("StartAndWait = %v, want nil once it is ready", err)
	}

	cfg.Provider.LLMURL = "http://" + closedPort(t)
	serveModels(t, listen(t, strings.TrimPrefix(cfg.Provider.LLMURL, "http://")), 1<<30)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if err := StartAndWait(ctx, cfg, t.TempDir()); !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "already bound") {
		t.Errorf("StartAndWait = %v, want an engine that is bound but not ready", err)
	}
	if started() {
		t.Error("a second engine was started")
	}
}

// The wait after a start looks at the configured address.
func TestTheStartedEngineIsLookedForAtItsURL(t *testing.T) {
	cfg, started := startWorld(t)
	opens := func(Kind, *Spec) { serveModels(t, listen(t, strings.TrimPrefix(cfg.Provider.LLMURL, "http://")), 1) }
	if err := StartAndWait(t.Context(), cfg, t.TempDir(), opens); err != nil {
		t.Errorf("StartAndWait = %v, want nil: the engine answers at %s", err, cfg.Provider.LLMURL)
	}
	waitStarted(t, started)
}

// A flock's master is up once its torch store is open: its HTTP API waits for
// the other machines.
func TestAMasterIsUpOnceItsStoreIsOpen(t *testing.T) {
	cfg, started := startWorld(t)
	join := closedPort(t)
	cfg.Provider.EngineArgs = masterArgs(t, join)
	opens := func(Kind, *Spec) { listen(t, join) }
	if err := StartAndWait(t.Context(), cfg, t.TempDir(), opens); err != nil {
		t.Errorf("StartAndWait = %v, want nil: the store opened", err)
	}
	waitStarted(t, started)

	// A master whose store is already open is left alone.
	again := func(Kind, *Spec) { t.Error("the running master was started again") }
	if err := StartAndWait(t.Context(), cfg, t.TempDir(), again); err != nil {
		t.Errorf("StartAndWait = %v, want nil: the store is open", err)
	}
}

// A master that exits before its store opens is a failed start.
func TestAMasterThatExitsIsAFailedStart(t *testing.T) {
	cfg, started := startWorld(t)
	cfg.Provider.EngineArgs = masterArgs(t, closedPort(t))
	if err := StartAndWait(t.Context(), cfg, t.TempDir()); err == nil || !started() {
		t.Errorf("StartAndWait = %v, started: %v; want a failed start", err, started())
	}
}

// An engine that is missing and one that is broken get different advice.
func TestAnEngineThatCannotBeStartedSaysWhy(t *testing.T) {
	home, _ := emptyMachine(t)
	cfg, _ := startWorld(t)
	cfg.Provider.EngineBin = ""
	if err := StartAndWait(t.Context(), cfg, t.TempDir()); err == nil || !strings.Contains(err.Error(), "vLLM is not installed") {
		t.Errorf("missing: %v", err)
	}
	program(t, filepath.Join(home, ".venv-vllm", "bin", "vllm"), "#!/no/such/python\n")
	if err := StartAndWait(t.Context(), cfg, t.TempDir()); err == nil || !strings.Contains(err.Error(), "vLLM cannot run (interpreter /no/such/python is missing") {
		t.Errorf("broken: %v", err)
	}
}
