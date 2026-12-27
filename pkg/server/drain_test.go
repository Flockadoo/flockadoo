package server

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Flockadoo/flockadoo/internal/testenv/fakeengine"
	"github.com/Flockadoo/flockadoo/internal/testenv/fakeplatform"
	"github.com/Flockadoo/flockadoo/pkg/capacity"
	"github.com/Flockadoo/flockadoo/pkg/llm"
)

// Plan item C2 (findings NET-3, NET-7, ENG-5; decisions DC5, DC9;
// invariant I7).

// withCapacity wires a capacity sender to the rig, as main does.
func withCapacity(t *testing.T, r *rig) *capacity.Sender {
	t.Helper()
	sender := capacity.NewSender(r.plat.URL, rigKey, r.s.SlotSnapshot, nil)
	sender.Active = r.s.TunnelActive
	r.s.SetCapacityNotify(sender.Notify)
	r.s.capacity = sender
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go sender.Loop(ctx)
	return sender
}

// awaitAccepting waits for a capacity report that says accepting is want.
func awaitAccepting(t *testing.T, r *rig, want bool) {
	t.Helper()
	needle := `"accepting":false`
	if want {
		needle = `"accepting":true`
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		posts := r.plat.Requests(http.MethodPost, "/api/provider/capacity")
		if len(posts) > 0 && strings.Contains(string(posts[len(posts)-1].Body), needle) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no capacity report with %s", needle)
}

// NET-7, I7, DC5: an engine that stops answering is reported as not
// accepting, requests are refused without an engine call, and when it
// answers again the client accepts again. It is not restarted.
func TestADeadEngineIsReportedNotAcceptingUntilItIsBack(t *testing.T) {
	r := newRig(t, 2)
	withCapacity(t, r)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.s.WatchEngine(ctx, 30*time.Millisecond)

	r.eng.SetReady(false)
	awaitAccepting(t, r, false)
	before := len(r.eng.Requests())
	if status, _ := r.call(t, streamBody, nil); status != http.StatusServiceUnavailable {
		t.Fatalf("a request while the engine is down = %d, want 503", status)
	}
	if len(r.eng.Requests()) != before {
		t.Fatal("a request reached an engine that is down")
	}
	r.eng.SetReady(true)
	awaitAccepting(t, r, true)
}

// NET-3, DC9: a stream in flight when the client stops is let finish; a
// not-accepting report goes out first, and a new request is refused.
func TestAStreamInFlightAtStopFinishes(t *testing.T) {
	r := newRig(t, 1)
	withCapacity(t, r)
	r.eng.Next(fakeengine.Stream("a", "b", "c", "d").Slow(100 * time.Millisecond))
	resp, err := r.send(context.Background(), streamBody, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	br := bufio.NewReader(resp.Body)
	if _, err := br.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	drained := make(chan error, 1)
	go func() { drained <- r.s.Drain(context.Background(), 5*time.Second) }()

	awaitAccepting(t, r, false)
	if status, _ := r.call(t, streamBody, nil); status != http.StatusServiceUnavailable {
		t.Fatalf("a request during the drain = %d, want 503", status)
	}
	rest, err := io.ReadAll(br)
	if err != nil || !strings.Contains(string(rest), "[DONE]") {
		t.Fatalf("the stream in flight did not finish: %v, %q", err, rest)
	}
	select {
	case err := <-drained:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the drain did not end when the stream did")
	}
}

// DC9: the drain waits no longer than its limit.
func TestTheDrainEndsAtItsLimit(t *testing.T) {
	r := newRig(t, 1)
	r.eng.Next(fakeengine.Stream("a").Stall(1))
	resp, err := r.send(context.Background(), streamBody, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	r.eng.AwaitInFlight(t, 1)
	start := time.Now()
	_ = r.s.Drain(context.Background(), 200*time.Millisecond)
	if d := time.Since(start); d < 200*time.Millisecond || d > 2*time.Second {
		t.Fatalf("the drain took %v with a limit of 200ms and a stream that never ends", d)
	}
}

// DC9: a second stop request ends the drain at once.
func TestASecondStopEndsTheDrainAtOnce(t *testing.T) {
	r := newRig(t, 1)
	r.eng.Next(fakeengine.Stream("a").Stall(1))
	resp, err := r.send(context.Background(), streamBody, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	r.eng.AwaitInFlight(t, 1)
	ctx, cancel := context.WithCancel(context.Background())
	drained := make(chan struct{})
	go func() {
		_ = r.s.Drain(ctx, 10*time.Second)
		close(drained)
	}()
	time.Sleep(50 * time.Millisecond)
	select {
	case <-drained:
		t.Fatal("the drain ended before the stream did and before its limit")
	default:
	}
	if _, _, accepting := r.s.SlotSnapshot(); accepting {
		t.Fatal("still accepting during the drain")
	}
	cancel()
	select {
	case <-drained:
	case <-time.After(time.Second):
		t.Fatal("the drain went on after the second stop")
	}
}

// I7, 6.4: only a connected tunnel may say accepting.
func TestOnlyAConnectedTunnelSaysAccepting(t *testing.T) {
	r := newRig(t, 1)
	// The gateway sees the session a moment before the client marks itself
	// connected, so wait for it.
	awaitSnapshotAccepting(t, r, true, "not accepting while connected")
	r.gw.RejectNext(http.StatusServiceUnavailable, "draining")
	r.gw.Drop()
	awaitSnapshotAccepting(t, r, false, "still accepting with the tunnel down")
}

func awaitSnapshotAccepting(t *testing.T, r *rig, want bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, _, accepting := r.s.SlotSnapshot(); accepting == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(msg)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// probedLLM counts the looks WatchEngine takes at the engine.
type probedLLM struct {
	fakeLLM
	looks atomic.Int32
	down  atomic.Bool
}

func (p *probedLLM) ListModels(context.Context) (*llm.ListModelsResponse, error) {
	p.looks.Add(1)
	if p.down.Load() {
		return nil, llm.ErrUnreachable
	}
	return &llm.ListModelsResponse{}, nil
}

// NET-7: with no interval given the engine is looked at every five seconds.
// One failed look is not an outage; the second in a row closes the gate, one
// good look opens it, and the count starts again.
func TestTheSecondFailedLookInARowClosesTheGate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		eng := &probedLLM{}
		s := newTestServer("http://unused", eng)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go s.WatchEngine(ctx, 0)

		time.Sleep(4 * time.Second)
		if n := eng.looks.Load(); n != 0 {
			t.Fatalf("%d looks in the first four seconds", n)
		}
		time.Sleep(2 * time.Second) // from here, one second after each look
		for i, step := range []struct{ down, accepting bool }{
			{false, true}, {true, true}, {true, false}, {true, false}, {false, true}, {true, true}, {false, true}, {true, true},
		} {
			eng.down.Store(step.down)
			time.Sleep(5 * time.Second)
			if n := int(eng.looks.Load()); n != i+2 {
				t.Fatalf("look %d: %d looks so far, want one every five seconds", i+2, n)
			}
			if got := s.admit().Snapshot().Accepting; got != step.accepting {
				t.Fatalf("look %d (down %v): accepting = %v, want %v", i+2, step.down, got, step.accepting)
			}
		}
	})
}

// NET-7: a request that cannot reach the engine has it looked at at once,
// not at the next tick.
func TestAFailedRequestHasTheEngineLookedAtAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		eng := &probedLLM{fakeLLM: fakeLLM{forwardErr: llm.ErrUnreachable}}
		s := newTestServer("http://unused", eng)
		if rec := postChat(s, "", `{"model":"m"}`); rec.Code != http.StatusBadGateway {
			t.Fatalf("with nothing watching the engine: %d, want 502", rec.Code)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go s.WatchEngine(ctx, time.Hour)
		synctest.Wait()
		postChat(s, "", `{"model":"m"}`)
		synctest.Wait()
		if n := eng.looks.Load(); n != 1 {
			t.Fatalf("%d looks after a failed request, want 1", n)
		}
	})
}

// DC9: a drain with no limit of its own gives a request a minute, the
// gateway's own drain time; one with a limit keeps to it.
func TestTheDrainsLimit(t *testing.T) {
	for limit, want := range map[time.Duration]time.Duration{
		-1:                     time.Minute,
		0:                      time.Minute,
		200 * time.Millisecond: 200 * time.Millisecond,
	} {
		synctest.Test(t, func(t *testing.T) {
			s := newTestServer("http://unused", &fakeLLM{})
			held, _ := s.admit().TryAcquire()
			defer held.Release()
			start := time.Now()
			err := s.Drain(context.Background(), limit)
			if took := time.Since(start); err == nil || took != want {
				t.Errorf("limit %v: drained in %v with error %v, want an error after %v", limit, took, err, want)
			}
		})
	}
}

// NET-3, DC9: the drain itself sends the final report, that this client no
// longer accepts, and only a report that failed is warned about.
func TestTheDrainSendsTheFinalReport(t *testing.T) {
	const warning = "the final capacity report failed"
	plat := fakeplatform.New(t, rigKey)
	for _, tc := range []struct {
		name     string
		reply    fakeplatform.Reply
		warnings int
	}{
		{"taken", fakeplatform.NoContent(), 0},
		{"refused", fakeplatform.JSON(http.StatusInternalServerError, map[string]string{"error": "down"}), 1},
	} {
		logs := observeLogs(t)
		s := newTestServer(plat.URL, &fakeLLM{})
		s.SetCapacitySender(capacity.NewSender(plat.URL, rigKey, s.SlotSnapshot, nil))
		before := len(plat.Requests(http.MethodPost, "/api/provider/capacity"))
		plat.Next(http.MethodPost, "/api/provider/capacity", tc.reply)
		if err := s.Drain(context.Background(), time.Second); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		posts := plat.Requests(http.MethodPost, "/api/provider/capacity")[before:]
		if len(posts) != 1 || !strings.Contains(string(posts[0].Body), `"accepting":false`) {
			t.Errorf("%s: the final reports were %+v, want one that is not accepting", tc.name, posts)
		}
		if n := logs.FilterMessage(warning).Len(); n != tc.warnings {
			t.Errorf("%s: %d warnings, want %d", tc.name, n, tc.warnings)
		}
	}
}
