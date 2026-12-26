package llm

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

// unreachable is a client for an engine that is not running.
func unreachable() *VLLMClient {
	return NewVLLMClient("http://127.0.0.1:1", time.Second).(*VLLMClient)
}

// cutShort is a client for an engine whose answer ends before its length.
func cutShort(t *testing.T) *VLLMClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte(`{"data":[`))
	}))
	t.Cleanup(srv.Close)
	return NewVLLMClient(srv.URL, 5*time.Second).(*VLLMClient)
}

// A plain answer is always bounded: no timeout, or a nonsense one, is the
// default, never "wait forever". A stream has none of its own (the relay's
// watchdog bounds it).
func TestNewClientFallsBackToTheDefaultTimeout(t *testing.T) {
	for given, want := range map[time.Duration]time.Duration{
		-time.Second:     120 * time.Second,
		0:                120 * time.Second,
		time.Nanosecond:  time.Nanosecond,
		45 * time.Second: 45 * time.Second,
	} {
		c := NewClient("vllm", "http://unused", given).(*VLLMClient)
		if c.client.Timeout != want {
			t.Errorf("timeout %v became %v, want %v", given, c.client.Timeout, want)
		}
		if c.stream.Timeout != 0 {
			t.Errorf("a stream has a client timeout of %v", c.stream.Timeout)
		}
	}
}

func TestListModels(t *testing.T) {
	got, err := engineServer(t, "/v1/models", 200, `{"object":"list","data":[{"id":"m","max_model_len":8192}]}`, 0).ListModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Models) != 1 || got.Models[0].ID != "m" || got.Models[0].MaxModelLen != 8192 {
		t.Fatalf("models = %+v", got.Models)
	}

	if _, err := unreachable().ListModels(context.Background()); !errors.Is(err, ErrUnreachable) {
		t.Errorf("an engine that is not running gave %v, want ErrUnreachable", err)
	}
	if _, err := engineServer(t, "/v1/models", 503, `{"data":[]}`, 0).ListModels(context.Background()); !errors.Is(err, ErrHTTP) {
		t.Errorf("a 503 gave %v, want ErrHTTP", err)
	}
	if _, err := cutShort(t).ListModels(context.Background()); err == nil {
		t.Error("an answer cut short gave no error")
	}
	if _, err := NewVLLMClient("http://bad host", time.Second).ListModels(context.Background()); err == nil {
		t.Error("a URL that is not one gave no error")
	}
}

// The engine gets the request's bytes as they came, on the path asked for,
// and its answer comes back whatever its status.
func TestForwardRequest(t *testing.T) {
	const body = `{"model":"m",  "stream":true}`
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/completions" || r.Header.Get("Content-Type") != "application/json" || string(got) != body {
			t.Errorf("the engine received %s %s %q", r.Method, r.URL.Path, got)
		}
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("answer"))
	}))
	defer engine.Close()
	for _, stream := range []bool{false, true} {
		resp, err := NewVLLMClient(engine.URL, 5*time.Second).ForwardRequest(context.Background(), "/v1/completions", []byte(body), stream)
		if err != nil {
			t.Fatalf("stream %v: %v", stream, err)
		}
		answer, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusTeapot || string(answer) != "answer" {
			t.Errorf("stream %v: %d %q, want the engine's own answer", stream, resp.StatusCode, answer)
		}
	}

	for name, c := range map[string]Client{"not running": unreachable(), "bad URL": NewVLLMClient("http://bad host", time.Second)} {
		resp, err := c.ForwardRequest(context.Background(), "/v1/completions", nil, false)
		if err == nil {
			_ = resp.Body.Close()
			t.Errorf("%s: no error", name)
		}
		if name == "not running" && !errors.Is(err, ErrUnreachable) {
			t.Errorf("%s: %v, want ErrUnreachable", name, err)
		}
	}
}

func TestLlamaServerContext(t *testing.T) {
	for body, want := range map[string]int64{
		llamaProps: 8192,
		`{}`:       0,
		`{"default_generation_settings":{"n_ctx":-1}}`: 0,
	} {
		if got, err := engineServer(t, "/props", 200, body, 0).LlamaServerContext(context.Background()); err != nil || got != want {
			t.Errorf("%s gave %d, %v, want %d", body, got, err, want)
		}
	}
	// vLLM has no /props.
	if _, err := engineServer(t, "/elsewhere", 200, llamaProps, 0).LlamaServerContext(context.Background()); !errors.Is(err, ErrHTTP) {
		t.Errorf("a 404 gave %v, want ErrHTTP", err)
	}
	if _, err := unreachable().LlamaServerContext(context.Background()); err == nil {
		t.Error("an engine that is not running gave no error")
	}
	if _, err := cutShort(t).LlamaServerContext(context.Background()); err == nil {
		t.Error("an answer cut short gave no error")
	}
}

// Only a failure to reach the engine is ErrUnreachable, however it is worded.
func TestWhatCountsAsUnreachable(t *testing.T) {
	if err := wrapRequestErr(nil); err != nil {
		t.Errorf("no error became %v", err)
	}
	for _, tc := range []struct {
		name        string
		err         error
		unreachable bool
	}{
		{"network operation", &net.OpError{Op: "read", Err: errors.New("reset")}, true},
		{"timeout", &url.Error{Op: "Post", URL: "u", Err: context.DeadlineExceeded}, true},
		{"refused, by its text", errors.New("Connection refused"), true},
		{"no host, by its text", errors.New("lookup engine: no such host"), true},
		{"connect, by its text", errors.New("connect: network is down"), true},
		{"dial, by its text", errors.New("dial tcp 127.0.0.1:8000"), true},
		{"a request error that is not a timeout", &url.Error{Op: "Post", URL: "u", Err: io.ErrUnexpectedEOF}, false},
		{"anything else", errors.New("malformed answer"), false},
	} {
		got := wrapRequestErr(tc.err)
		if errors.Is(got, ErrUnreachable) != tc.unreachable {
			t.Errorf("%s: %v, unreachable want %v", tc.name, got, tc.unreachable)
		}
		if !errors.Is(got, tc.err) {
			t.Errorf("%s: the cause was lost: %v", tc.name, got)
		}
	}
}
