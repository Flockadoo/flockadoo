package compat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Hidden models plan, HM2: setup's catalog sends the provider's credential
// (a flock worker's join code too), none without one, and a failed call never
// shows the credential (I12).
func TestTheSetupCatalogSendsTheProvidersCredential(t *testing.T) {
	var got []string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Authorization"))
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
	}))
	defer srv.Close()
	for _, cred := range []string{"join-abc", ""} {
		if _, err := FetchCatalog(context.Background(), srv.URL, "vllm", cred); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 2 || got[0] != "Bearer join-abc" || got[1] != "" {
		t.Fatalf("authorization headers %q; want the credential, then none", got)
	}

	status = http.StatusInternalServerError
	_, err := FetchCatalog(context.Background(), srv.URL, "vllm", "sk-secret-provider-key")
	if err == nil || strings.Contains(err.Error(), "sk-secret-provider-key") {
		t.Fatalf("error %v: want one, without the credential", err)
	}
}
