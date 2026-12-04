package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// An engine never redirects. Following one would fetch whatever address it
// names and send the answer back as the engine's.
func TestAnEngineRedirectIsNotFollowed(t *testing.T) {
	var reached atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Add(1)
		_, _ = w.Write([]byte(`{"data":[{"id":"secret"}]}`))
	}))
	defer other.Close()
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/latest/meta-data", http.StatusFound)
	}))
	defer engine.Close()

	c := NewVLLMClient(engine.URL, 5*time.Second)
	if got, err := c.ListModels(context.Background()); err == nil {
		t.Errorf("ListModels = %+v, want an error", got)
	}
	for _, stream := range []bool{false, true} {
		body := []byte(`{"model":"m"}`)
		if stream {
			body = []byte(`{"model":"m","stream":true}`)
		}
		resp, err := c.ForwardRequest(context.Background(), "/v1/chat/completions", body, stream)
		if err == nil {
			if resp.StatusCode != http.StatusFound {
				t.Errorf("stream %v: status %d, want the engine's own 302", stream, resp.StatusCode)
			}
			_ = resp.Body.Close()
		}
	}
	if n := reached.Load(); n != 0 {
		t.Errorf("the redirect was followed %d times", n)
	}
}
