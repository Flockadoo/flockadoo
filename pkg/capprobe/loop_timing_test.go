package capprobe

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// roundTrip is an engine without a network, so a synctest clock times it.
type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func engineAnswer(r *http.Request, status int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// With the default waits, the loop looks again after 5 seconds while the
// engine is busy or not answering, and when a fingerprint is new. It retries an
// unverified check after a minute, that check alone, and looks for a changed
// deployment every minute.
func TestWhenTheLoopLooksAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		// A loop that never gets as far as the last fingerprint ends too.
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
		defer cancel()
		var busy, reads []time.Duration
		probes := map[string][]time.Duration{}
		fingerprints := []string{"", "fp", "fp", "fp", "new", "new"}
		w := &Watcher{
			EngineURL: "http://engine",
			Model:     "m",
			Client: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					return nil, err
				}
				name := probeName(body)
				probes[name] = append(probes[name], time.Since(start))
				if name == "tools" && len(probes[name]) == 1 {
					return engineAnswer(r, http.StatusTooManyRequests, "busy")
				}
				return engineAnswer(r, http.StatusOK, passingAnswer(name))
			})},
			Idle: func() bool {
				if len(busy) == 2 {
					return true
				}
				busy = append(busy, time.Since(start))
				return false
			},
			Fingerprint: func() string {
				reads = append(reads, time.Since(start))
				if len(reads) > len(fingerprints) {
					cancel()
					return ""
				}
				return fingerprints[len(reads)-1]
			},
		}
		w.Loop(ctx)

		at := func(seconds ...int) []time.Duration {
			var out []time.Duration
			for _, s := range seconds {
				out = append(out, time.Duration(s)*time.Second)
			}
			return out
		}
		if want := at(0, 5); !slices.Equal(busy, want) {
			t.Errorf("found the engine busy at %v, want %v", busy, want)
		}
		if want := at(10, 15, 75, 135, 195, 200, 260); !slices.Equal(reads, want) {
			t.Errorf("read the fingerprint at %v, want %v", reads, want)
		}
		for name, want := range map[string][]time.Duration{
			"tools":        at(15, 75, 200),
			"forced_tools": at(15, 200),
			"json_object":  at(15, 200),
			"json_schema":  at(15, 200),
			"logprobs":     at(15, 200),
			"reasoning":    nil,
		} {
			if !slices.Equal(probes[name], want) {
				t.Errorf("%s was checked at %v, want %v", name, probes[name], want)
			}
		}
	})
}

// A check gives the engine 2 minutes. No answer by then says nothing about the
// feature.
func TestAnEngineThatDoesNotAnswerIsUnverified(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		})}
		start := time.Now()
		got := probe(t.Context(), client, "http://engine", "m", "tools")
		if got != (probeResult{outcome: Unverified}) {
			t.Errorf("probe = %+v, want unverified", got)
		}
		if took := time.Since(start); took != 2*time.Minute {
			t.Errorf("gave up after %v, want 2m", took)
		}
	})
}

// The client's own limit is 10 seconds longer than a check's, so the check's
// limit is the one that ends it.
func TestTheDefaultClientOutlastsACheck(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := &Watcher{}
	w.Loop(ctx)
	if got := w.Client.Timeout; got != 2*time.Minute+10*time.Second {
		t.Errorf("client timeout = %v, want 2m10s", got)
	}
}
