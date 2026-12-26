package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/internal/testenv/fakeengine"
	"github.com/Flockadoo/flockadoo/internal/testenv/fakegateway"
	"github.com/Flockadoo/flockadoo/internal/testenv/fakeplatform"
	"github.com/Flockadoo/flockadoo/pkg/connect"
	"github.com/Flockadoo/flockadoo/pkg/health"
	"github.com/Flockadoo/flockadoo/pkg/llm"
	"github.com/Flockadoo/flockadoo/pkg/verify"
)

// Plan item C1, decision DC8: a key rejected at start leaves the client up,
// with the reason on the dashboard; it does not exit.
func TestAKeyRejectedAtStartLeavesTheClientUp(t *testing.T) {
	gw := fakegateway.New(t, "the-right-key")
	cfg := &config.Config{}
	cfg.Provider.URL = gw.URL
	cfg.Provider.APIKey = "a-revoked-key"
	cfg.Provider.Engine = "vllm"
	cfg.Server.Host = "127.0.0.1"
	s := &Server{config: cfg, ctx: context.Background()}
	errc := make(chan error, 1)
	go func() { errc <- s.Start() }()
	t.Cleanup(func() { _ = s.Stop(context.Background()) })
	select {
	case err := <-errc:
		t.Fatalf("Start returned %v; a rejected key must leave the client up", err)
	case <-time.After(time.Second):
	}
	if snap := s.snapshot(context.Background()); snap.Connection != "rejected" || snap.ConnectionReason == "" {
		t.Fatalf("dashboard connection %q (%q), want rejected with the reason", snap.Connection, snap.ConnectionReason)
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("waited 5s for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// DC8: Start gives the first dial time to finish before the dashboard opens,
// so a rejected key shows from the first look. NET-5: the listener it then
// opens bounds a slow header and an idle connection.
func TestStartWaitsForTheFirstDial(t *testing.T) {
	dialled, answer := make(chan struct{}, 1), make(chan struct{})
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		dialled <- struct{}{}
		<-answer
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer gw.Close()
	cfg := &config.Config{}
	cfg.Provider.URL = gw.URL
	cfg.Server.Host = "127.0.0.1"
	s := &Server{config: cfg, ctx: context.Background()}
	go func() { _ = s.Start() }()
	t.Cleanup(func() { _ = s.Stop(context.Background()) })
	listener := func() *http.Server {
		s.lifeMu.Lock()
		defer s.lifeMu.Unlock()
		return s.server
	}

	<-dialled
	time.Sleep(200 * time.Millisecond)
	early := listener()
	close(answer)
	if early != nil {
		t.Fatal("the dashboard opened before the first dial had finished")
	}
	eventually(t, "the listener", func() bool { return listener() != nil })
	if srv := listener(); srv.ReadHeaderTimeout != 10*time.Second || srv.IdleTimeout != 2*time.Minute {
		t.Fatalf("header timeout %v, idle timeout %v, want 10s and 2m", srv.ReadHeaderTimeout, srv.IdleTimeout)
	}
}

// Start draws the console itself, not at the first request or tick.
func TestStartDrawsTheConsole(t *testing.T) {
	s, _ := gatewayServer(t, "key", "key")
	console, _ := s.console.(*lockedBuffer)
	eventually(t, "the first frame", func() bool { return strings.Contains(console.lastFrame(), "FLOCKADOO PROVIDER CLIENT") })
}

// DC8: a tunnel that stopped for good is logged as an error. One that ended
// because the client is stopping is not.
func TestOnlyATunnelThatFailedIsLoggedAsStopped(t *testing.T) {
	const message = "provider connection stopped"
	t.Run("a rejected key", func(t *testing.T) {
		logs := observeLogs(t)
		gatewayServer(t, "the-right-key", "a-revoked-key")
		eventually(t, "the log line", func() bool { return logs.FilterMessage(message).Len() == 1 })
	})
	t.Run("a normal stop", func(t *testing.T) {
		logs := observeLogs(t)
		s, gw := gatewayServer(t, "key", "key")
		gw.AwaitSession(t)
		_ = s.Stop(context.Background())
		eventually(t, "the tunnel to stop", func() bool { return s.tunnel().State() == connect.Stopped })
		time.Sleep(100 * time.Millisecond) // the line, if any, comes just after
		if n := logs.FilterMessage(message).Len(); n != 0 {
			t.Fatal("a normal stop was logged as a failed connection")
		}
	})
}

// Each connect sends a health report, and only one that failed is logged.
func TestAConnectSendsAHealthReport(t *testing.T) {
	const path, message = "/api/provider/health", "health report after connect failed"
	plat := fakeplatform.New(t, rigKey)
	eng := fakeengine.VLLM(t, fakeengine.Model(rigModel))
	s := newTestServer(plat.URL, llm.NewClient("vllm", eng.URL, 5*time.Second))
	s.config.Provider.APIKey = rigKey
	s.ctx = context.Background()
	s.healthReporter = health.NewReporter(s.config, nil, s.llmClient)
	logs := observeLogs(t)

	s.onConnect()
	if n := len(plat.Requests(http.MethodPost, path)); n != 1 {
		t.Fatalf("%d health reports after a connect, want 1", n)
	}
	if n := logs.FilterMessage(message).Len(); n != 0 {
		t.Fatal("a report that was taken was logged as failed")
	}
	plat.Next(http.MethodPost, path, fakeplatform.JSON(http.StatusInternalServerError, map[string]string{"error": "down"}))
	s.onConnect()
	if n := logs.FilterMessage(message).Len(); n != 1 {
		t.Fatalf("a refused report was logged %d times, want 1", n)
	}
}

// NET-4: while the client infers that another one shares its key, it is still
// trying: the row gives the reason and is not drawn as failed.
func TestAConnectionThatKeepsEndingShowsWhyAndIsNotFailed(t *testing.T) {
	gw := fakegateway.New(t, "key")
	s := newTestServer("http://unused", &fakeLLM{})
	c := connect.New(gw.URL, "key", http.NotFoundHandler(), nil)
	// Long enough after the third drop to look: 400 ms, then a refused dial
	// and 800 ms.
	c.Timing = connect.Timing{BaseDelay: 100 * time.Millisecond, MaxDelay: 10 * time.Second, Stable: time.Hour}
	s.connector = c
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = c.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	for i := 1; i <= 3; i++ {
		gw.AwaitDials(t, i)
		gw.AwaitSession(t)
		if i == 3 {
			gw.RejectNext(http.StatusServiceUnavailable, "busy")
		}
		gw.Drop()
	}
	eventually(t, "a row with the reason", func() bool {
		row, failed := s.platformConnection()
		return !failed && strings.HasPrefix(row, "connecting (") && strings.Contains(row, "another client")
	})
}

// Plan item B3: a server made without a verifier serves every model, and one
// made with a verifier asks it.
func TestCreateServerKeepsTheVerifier(t *testing.T) {
	cfg := &config.Config{}
	cfg.Provider.Engine = "vllm"
	if s := CreateServer(context.Background(), cfg, nil, nil, nil); s.verifier != nil {
		t.Error("no verifier became one that is not nil")
	}
	v := &verify.Verifier{}
	if s := CreateServer(context.Background(), cfg, nil, nil, v); s.verifier != v {
		t.Error("the verifier was dropped: every model would be served")
	}
}
