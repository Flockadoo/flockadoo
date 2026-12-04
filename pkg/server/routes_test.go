package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// Which method and path reaches a handler. 404 and 405 never reach one, so a
// server with nothing wired up is enough for them.
func TestRoutesRefuseWhatTheyDoNotServe(t *testing.T) {
	s := &Server{}
	for name, tc := range map[string]struct {
		h            http.Handler
		method, path string
		want         int
	}{
		"inference unknown path": {s.inferenceMux(), http.MethodPost, "/v1/models", http.StatusNotFound},
		"inference wrong method": {s.inferenceMux(), http.MethodGet, "/v1/chat/completions", http.StatusMethodNotAllowed},
		"inference longer path":  {s.inferenceMux(), http.MethodPost, "/v1/completions/x", http.StatusNotFound},
		"local unknown path":     {s.localMux(), http.MethodGet, "/nothing", http.StatusNotFound},
		"local wrong method":     {s.localMux(), http.MethodPost, "/api/status", http.StatusMethodNotAllowed},
		"local no inference":     {s.localMux(), http.MethodPost, "/v1/chat/completions", http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		tc.h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil))
		if rec.Code != tc.want {
			t.Errorf("%s: %d, want %d", name, rec.Code, tc.want)
		}
	}
}
