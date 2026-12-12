package verify

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// Hidden models plan, HM2: the running client's catalog sends the provider's
// credential, so our trusted provider still finds (and verifies) a model the
// catalog hides from everyone else; without one it sends no header.
func TestTheCatalogSendsTheProvidersCredential(t *testing.T) {
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.Header.Get("Authorization"))
		mu.Unlock()
		_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
	}))
	defer srv.Close()
	for _, cred := range []string{"sk-provider", ""} {
		if err := NewCatalog(srv.URL, "vllm", cred).Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 2 || got[0] != "Bearer sk-provider" || got[1] != "" {
		t.Fatalf("authorization headers %q; want the credential, then none", got)
	}
}
