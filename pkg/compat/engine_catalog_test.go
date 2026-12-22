package compat

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// --engine alone asks the server for that engine's builds. It asked for the
// OS's default, so on Linux and macOS --engine llama_cpp listed nothing.
func TestTheEngineChoosesTheCatalogThatIsFetched(t *testing.T) {
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Query().Get("service_type")
		_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
	}))
	defer srv.Close()
	for _, tc := range []struct{ goos, engine, providerType, want string }{
		{"linux", "llama_cpp", "", "llama_cpp"},
		{"darwin", "llama_cpp", "", "llama_cpp"},
		{"linux", "vllm", "", "vllm"},
		{"darwin", "vllm-metal", "", "vllm"},
		{"windows", "vllm", "", "llama_cpp"},
		{"linux", "llama_cpp", "vllm", "vllm"}, // an explicit --provider-type wins
	} {
		opts := Options{CatalogURL: srv.URL, Engine: tc.engine, ProviderType: tc.providerType}
		if _, err := loadEntries(t.Context(), opts, tc.goos); err != nil {
			t.Fatal(err)
		}
		if asked != tc.want {
			t.Errorf("%+v asked for %q", tc, asked)
		}
	}
}
