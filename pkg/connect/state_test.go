package connect

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Flockadoo/flockadoo/internal/testenv/fakegateway"
	"github.com/Flockadoo/flockadoo/pkg/logger"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// Plan item C1 (findings NET-2, NET-4, NET-5; decision DC8): the tunnel's
// lifecycle, one test per transition of section 6.4 that is wrong today.

func fastTiming() Timing {
	return Timing{BaseDelay: 10 * time.Millisecond, MaxDelay: 40 * time.Millisecond, Stable: time.Hour,
		KeepAlive: time.Hour, KeepAliveTimeout: time.Second, ReadHeaderTimeout: time.Second}
}

func runClient(t *testing.T, gw *fakegateway.Gateway, key string, timing Timing) *Client {
	t.Helper()
	c := New(gw.URL, key, http.NotFoundHandler(), nil)
	c.Timing = timing
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = c.Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
	return c
}

func awaitState(t *testing.T, c *Client, want State) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for c.State() != want {
		if time.Now().After(deadline) {
			t.Fatalf("state = %v (%q), want %v", c.State(), c.Reason(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// noMoreDials fails if the client dials again within a few reconnect delays.
func noMoreDials(t *testing.T, gw *fakegateway.Gateway) {
	t.Helper()
	n := len(gw.Dials())
	time.Sleep(300 * time.Millisecond)
	if m := len(gw.Dials()); m != n {
		t.Fatalf("a terminal client dialled again (%d dials, then %d)", n, m)
	}
}

// NET-2, DC8: a key rejected on a later dial is terminal: the client stops
// dialling and says why, and stays up.
func TestAKeyRejectedOnALaterDialIsTerminal(t *testing.T) {
	gw := fakegateway.New(t, "key")
	c := runClient(t, gw, "key", fastTiming())
	gw.AwaitSession(t)
	gw.RejectNext(http.StatusUnauthorized, "invalid API key")
	gw.Drop()
	awaitState(t, c, Rejected)
	if !c.State().Terminal() || !strings.Contains(c.Reason(), "rejected") {
		t.Fatalf("state %v, reason %q: want a terminal state that says the key was rejected", c.State(), c.Reason())
	}
	noMoreDials(t, gw)
}

// DC8: a session the gateway says was replaced by a newer one is terminal.
func TestAReplacedSessionIsTerminal(t *testing.T) {
	gw := fakegateway.New(t, "key")
	c := runClient(t, gw, "key", fastTiming())
	gw.AwaitSession(t)
	gw.ReplaceWithReason(CloseReplaced, "replaced by a newer session")
	awaitState(t, c, Replaced)
	if !strings.Contains(c.Reason(), "another") {
		t.Fatalf("reason %q does not say another client took over", c.Reason())
	}
	noMoreDials(t, gw)
}

// 6.4: a 426 on the dial means this version is too old: terminal, and says so.
func TestAnUpgradeRequiredIsTerminal(t *testing.T) {
	gw := fakegateway.New(t, "key")
	gw.RejectNext(http.StatusUpgradeRequired, "client upgrade required")
	c := runClient(t, gw, "key", fastTiming())
	awaitState(t, c, UpgradeRequired)
	if !strings.Contains(c.Reason(), "update") {
		t.Fatalf("reason %q does not say to update", c.Reason())
	}
	noMoreDials(t, gw)
}

// NET-4, DC8: until the gateway names a replacement, several short sessions
// in a row name the likely cause, and the client keeps trying.
func TestShortSessionsInARowNameTheLikelyCause(t *testing.T) {
	gw := fakegateway.New(t, "key")
	c := runClient(t, gw, "key", fastTiming())
	for i := 1; i <= 3; i++ {
		gw.AwaitDials(t, i)
		if r := c.Reason(); r != "" {
			t.Fatalf("after %d short sessions the reason is already %q", i-1, r)
		}
		gw.AwaitSession(t)
		gw.Drop()
	}
	gw.AwaitDials(t, 4)
	if !strings.Contains(c.Reason(), "another client") {
		t.Fatalf("after three short sessions the reason is %q; want it to name another client using this key", c.Reason())
	}
	if c.State().Terminal() {
		t.Fatal("an inferred replacement stopped the client; only the gateway's word is final")
	}
}

func observeLogs(t *testing.T) *observer.ObservedLogs {
	t.Helper()
	core, logs := observer.New(zapcore.DebugLevel)
	logger.SetDefaultLogger(&logger.Logger{Logger: zap.New(core)})
	t.Cleanup(func() { logger.SetDefaultLogger(&logger.Logger{Logger: zap.NewNop()}) })
	return logs
}

// 6.4: OnState runs when the state or its reason changes and not otherwise,
// and only the move to a terminal state is logged as an error, once.
func TestOnlyAChangeOfStateIsReported(t *testing.T) {
	logs := observeLogs(t)
	c := New("", "", nil, nil)
	var got []State
	c.OnState = func(s State) { got = append(got, s) }
	steps := []struct {
		state    State
		reason   string
		reported bool
		errors   int
	}{
		{Dialing, "", false, 0},
		{Dialing, "why", true, 0},
		{Backoff, "why", true, 0},
		{Backoff, "why", false, 0},
		{Rejected, "bad key", true, 1},
		{Rejected, "bad key", false, 1},
	}
	for i, step := range steps {
		before := len(got)
		c.setState(step.state, step.reason)
		if reported := len(got) > before; reported != step.reported {
			t.Errorf("step %d (%v, %q): reported = %v, want %v", i, step.state, step.reason, reported, step.reported)
		}
		if n := logs.FilterLevelExact(zapcore.ErrorLevel).Len(); n != step.errors {
			t.Errorf("step %d (%v, %q): %d errors logged so far, want %d", i, step.state, step.reason, n, step.errors)
		}
	}
}

// NET-5: a library's line reaches the log file; a blank one does not.
func TestALibrarysLogLineReachesTheLog(t *testing.T) {
	logs := observeLogs(t)
	for _, line := range []string{" \n", "yamux: keepalive failed\n"} {
		if n, err := (logWriter{}).Write([]byte(line)); n != len(line) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", line, n, err)
		}
	}
	if all := logs.All(); len(all) != 1 || all[0].Message != "yamux: keepalive failed" || all[0].Level != zapcore.WarnLevel {
		t.Fatalf("logged %+v, want the one line as a warning", all)
	}
}

// U2, 6.4: a gateway that stops answering without closing is found by the
// keepalive, and the client dials again.
func TestAHalfOpenGatewayIsFound(t *testing.T) {
	gw := fakegateway.New(t, "key")
	timing := fastTiming()
	timing.KeepAlive, timing.KeepAliveTimeout = 50*time.Millisecond, 100*time.Millisecond
	runClient(t, gw, "key", timing)
	gw.AwaitSession(t)
	start := time.Now()
	gw.Blackhole()
	gw.AwaitDials(t, 2)
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("the half-open session was found after %v", d)
	}
}

// NET-5: a stream that sends half a request header is closed within the
// header timeout.
func TestAStalledRequestHeaderIsClosed(t *testing.T) {
	gw := fakegateway.New(t, "key")
	timing := fastTiming()
	timing.ReadHeaderTimeout = 200 * time.Millisecond
	runClient(t, gw, "key", timing)
	gw.AwaitSession(t)
	stream, err := gw.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	if _, err := stream.Write([]byte("POST /v1/chat/completions HTTP/1.1\r\nHost: provider\r\n")); err != nil {
		t.Fatal(err)
	}
	_ = stream.SetReadDeadline(time.Now().Add(3 * time.Second))
	start := time.Now()
	// Read until the client closes the stream (net/http may answer 408 first).
	_, _ = io.Copy(io.Discard, stream)
	if time.Since(start) > 2*time.Second {
		t.Fatalf("the stalled stream was still open after %v", time.Since(start))
	}
}
