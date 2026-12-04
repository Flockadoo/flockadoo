package capprobe

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Flockadoo/flockadoo/pkg/nodeapi"
	"github.com/Flockadoo/flockadoo/pkg/version"
)

// The server's version gate answers 426 to a call that names no client
// version, so every capability report must carry it. An embedding model is
// reported at once, with no engine needed.
func TestCapabilityReportsCarryTheClientVersion(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got := make(chan http.Header, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.Header.Clone()
		if r.URL.Path == "/api/provider/capabilities" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write([]byte(`{"fingerprint":"fp","revision":1}`))
	}))
	defer srv.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		(&Watcher{PlatformURL: srv.URL, APIKey: "k", Embedding: true, Fingerprint: func() string { return "fp" }}).Loop(ctx)
	}()
	for i := 0; i < 2; i++ {
		select {
		case h := <-got:
			if h.Get(nodeapi.HeaderClientVersion) != version.Version || h.Get("User-Agent") != version.UserAgent() {
				t.Errorf("platform call %d: version %q, user agent %q", i+1, h.Get(nodeapi.HeaderClientVersion), h.Get("User-Agent"))
			}
		case <-ctx.Done():
			t.Fatal("no capability report")
		}
	}
	cancel()
	<-done
}
