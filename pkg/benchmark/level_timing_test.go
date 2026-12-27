package benchmark

import (
	"context"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// part is text an engine sends this long after the part before it.
type part struct {
	after time.Duration
	text  string
}

// timedBody is a response body that arrives in parts, one for each Read.
type timedBody struct{ parts []part }

func (b *timedBody) Read(p []byte) (int, error) {
	if len(b.parts) == 0 {
		return 0, io.EOF
	}
	next := b.parts[0]
	b.parts = b.parts[1:]
	time.Sleep(next.after)
	return copy(p, next.text), nil
}

// memoryEngine answers without a network, so a synctest clock times it
// exactly. It is called with the number of the request, counted from 1. No
// parts is a failed request.
type memoryEngine struct {
	requests atomic.Int32
	answer   func(request int32) []part
}

func (e *memoryEngine) RoundTrip(r *http.Request) (*http.Response, error) {
	parts := e.answer(e.requests.Add(1))
	status := http.StatusOK
	if len(parts) == 0 {
		status = http.StatusServiceUnavailable
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(&timedBody{parts}), Request: r}, nil
}

// stream is a chat answer: the first token after ttft, the others gap apart,
// and the end of the stream after end.
func stream(ttft, gap time.Duration, tokens int, end time.Duration) []part {
	const token = `data: {"choices":[{"delta":{"content":"x"}}]}` + "\n\n"
	parts := []part{{ttft, token}}
	for range tokens - 1 {
		parts = append(parts, part{gap, token})
	}
	return append(parts, part{end, "data: [DONE]\n\n"})
}

// embedded is an embedding answer that arrives after d.
func embedded(d time.Duration) []part {
	return []part{{d, `{"data":[{"embedding":[0.011,-0.024,0.093]}]}`}}
}

type levelFunc func(context.Context, *http.Client, string, string, int) LevelResult

// timeLevel runs one level of n requests against answer on a fake clock.
func timeLevel(t *testing.T, run levelFunc, n int, answer func(int32) []part) LevelResult {
	t.Helper()
	var got LevelResult
	synctest.Test(t, func(t *testing.T) {
		client := &http.Client{Transport: &memoryEngine{answer: answer}}
		got = run(t.Context(), client, "http://engine", "m", n)
	})
	return got
}

// A level reports its slowest first token, its slowest stream and the tokens
// of all streams over the time the level took. A failed stream only counts as
// an error.
func TestAChatLevelIsTimed(t *testing.T) {
	got := timeLevel(t, RunLevel, 3, func(request int32) []part {
		switch request {
		case 1: // 4 tokens in 200ms after the first: 20 a second
			return stream(100*time.Millisecond, 50*time.Millisecond, 5, 0)
		case 2: // 2 tokens in 200ms after the first: 10 a second
			return stream(300*time.Millisecond, 100*time.Millisecond, 3, 0)
		}
		return nil
	})
	want := LevelResult{N: 3, Errors: 1, P95TTFT: 300 * time.Millisecond, MinDecodeTPS: 10, AggregateTPS: 8 / 0.5}
	if got != want {
		t.Errorf("level = %+v, want %+v", got, want)
	}
}

// A speed needs two tokens and time between them. Without that, the stream's
// speed is its token count. It is never 0 and never infinite: an infinite
// speed cannot be saved as JSON.
func TestAStreamTooShortToTime(t *testing.T) {
	for name, tc := range map[string]struct {
		answer []part
		want   LevelResult
	}{
		"one token": {
			stream(100*time.Millisecond, 0, 1, 400*time.Millisecond),
			LevelResult{N: 1, P95TTFT: 100 * time.Millisecond, MinDecodeTPS: 1, AggregateTPS: 1 / 0.5},
		},
		"all tokens at once": {
			stream(500*time.Millisecond, 0, 4, 0),
			LevelResult{N: 1, P95TTFT: 500 * time.Millisecond, MinDecodeTPS: 4, AggregateTPS: 4 / 0.5},
		},
		"no time at all": {
			stream(0, 0, 4, 0),
			LevelResult{N: 1, MinDecodeTPS: 4},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := timeLevel(t, RunLevel, 1, func(int32) []part { return tc.answer })
			if got != tc.want {
				t.Errorf("level = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// An embedding level reports its slowest answer and the inputs embedded over
// the time the level took. A failed request only counts as an error.
func TestAnEmbeddingLevelIsTimed(t *testing.T) {
	got := timeLevel(t, runEmbeddingLevel, 3, func(request int32) []part {
		switch request {
		case 1:
			return embedded(100 * time.Millisecond)
		case 2:
			return embedded(500 * time.Millisecond)
		}
		return nil
	})
	want := LevelResult{N: 3, Errors: 1, P95Latency: 500 * time.Millisecond, InputsPerSecond: 2 / 0.5}
	if got != want {
		t.Errorf("level = %+v, want %+v", got, want)
	}

	got = timeLevel(t, runEmbeddingLevel, 1, func(int32) []part { return embedded(0) })
	if want := (LevelResult{N: 1}); got != want {
		t.Errorf("a level that took no time = %+v, want %+v", got, want)
	}
}

// A 200 without an embedding in it is an error, not a fast answer.
func TestAnAnswerWithoutAnEmbeddingIsAnError(t *testing.T) {
	for _, body := range []string{
		`{"data":[]}`,
		`{"data":[{}]}`,
		`{"data":[{"embedding":[]}]}`,
		`not JSON`,
	} {
		got := timeLevel(t, runEmbeddingLevel, 1, func(int32) []part { return []part{{time.Second, body}} })
		if want := (LevelResult{N: 1, Errors: 1}); got != want {
			t.Errorf("answer %s: level = %+v, want %+v", body, got, want)
		}
	}
}
