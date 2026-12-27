package compat

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The models of a catalog that every engine and OS can serve: one that fits
// any machine and one that fits none.
const everywhere = `[
 {"alias":"org/small","service_type":"vllm","min_size_bytes":1000,"is_active":true,"engines":["vllm","vllm-metal","llama_cpp"]},
 {"alias":"org/huge","service_type":"vllm","min_size_bytes":1000000000000000,"is_active":true,"engines":["vllm","vllm-metal","llama_cpp"]}]`

func catalogFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "catalog.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// compatibility runs the command on a machine without GPU tools.
func compatibility(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
	var out, errOut bytes.Buffer
	err = Run(t.Context(), args, &out, &errOut)
	return out.String(), errOut.String(), err
}

func TestCompatibilityHelpRunsNothing(t *testing.T) {
	for _, arg := range []string{"--help", "help"} {
		stdout, stderr, err := compatibility(t, arg)
		if err != nil || stdout != "" || stderr != compatibilityHelp {
			t.Errorf("%s: stdout %q, stderr %q, %v; want the help alone", arg, stdout, stderr, err)
		}
	}
}

func TestCompatibilityRefusesWhatItDoesNotKnow(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--nope"}, "flag provided but not defined: -nope"},
		{[]string{"now"}, "unexpected argument: now"},
		{[]string{"--provider-type", "vllm-metal"}, "--provider-type must be vllm, llama_cpp, or empty"},
		{[]string{"--engine", "ollama"}, "--engine must be vllm, vllm-metal, llama_cpp, or empty"},
	} {
		if stdout, _, err := compatibility(t, tc.args...); err == nil || err.Error() != tc.want || stdout != "" {
			t.Errorf("%q: %v, stdout %q; want %q", tc.args, err, stdout, tc.want)
		}
	}
}

func TestCompatibilityTakesEveryEngineAndProviderType(t *testing.T) {
	path := catalogFile(t, everywhere)
	for _, args := range [][]string{
		{"--provider-type", " VLLM "}, {"--provider-type", ""},
		{"--engine", "vllm"}, {"--engine", "vllm-metal"}, {"--engine", " Llama_cpp "},
	} {
		stdout, _, err := compatibility(t, append(args, "--offline-catalog", path)...)
		if err != nil || !strings.Contains(stdout, "org/small") {
			t.Errorf("%q: %v\n%s", args, err, stdout)
		}
	}
	stdout, _, err := compatibility(t, "--provider-type", "llama_cpp", "--offline-catalog", path)
	if err != nil || !strings.Contains(stdout, "No models to display.") {
		t.Errorf("llama_cpp: %v\n%s\nwant none of the vllm rows", err, stdout)
	}
}

func TestCompatibilityJSONLeavesOutWhatIsTooLargeOnRequest(t *testing.T) {
	path := catalogFile(t, everywhere)
	for flag, want := range map[string]string{"--show-too-large": "org/small org/huge", "--show-too-large=false": "org/small"} {
		stdout, _, err := compatibility(t, "--json", flag, "--offline-catalog", path)
		if err != nil {
			t.Fatal(err)
		}
		var report Report
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatalf("%v in %s", err, stdout)
		}
		var shown []string
		for _, m := range report.Models {
			shown = append(shown, m.Alias)
		}
		if got := strings.Join(shown, " "); got != want || report.Summary.Total != 2 || report.Summary.TooLarge != 1 {
			t.Errorf("%s: models %q, summary %+v; want %q of 2", flag, got, report.Summary, want)
		}
	}
}

// The flag names the platform before the environment does.
func TestCompatibilityAsksThePlatformItIsPointedAt(t *testing.T) {
	platform := func(alias string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"object":"list","data":` + strings.ReplaceAll(everywhere, "org/small", alias) + `}`))
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	t.Setenv("FLOCKADOO_URL", platform("from/environment"))
	if stdout, _, err := compatibility(t, "--catalog-url", platform("from/flag")); err != nil || !strings.Contains(stdout, "from/flag") {
		t.Fatalf("%v\n%s\nwant the flag's platform", err, stdout)
	}
	if stdout, _, err := compatibility(t); err != nil || !strings.Contains(stdout, "from/environment") {
		t.Errorf("%v\n%s\nwant the environment's platform", err, stdout)
	}
}

func TestAnOfflineCatalogIsAListOrABareArray(t *testing.T) {
	for _, content := range []string{everywhere, `{"object":"list","data":` + everywhere + `}`} {
		entries, err := LoadOfflineCatalog(catalogFile(t, content), "")
		if err != nil || len(entries) != 2 || entries[0].Alias != "org/small" {
			t.Errorf("%d entries, %v; want both models", len(entries), err)
		}
	}
	if _, err := LoadOfflineCatalog(catalogFile(t, "not JSON"), ""); err == nil || !strings.HasPrefix(err.Error(), "decode offline catalog: ") {
		t.Errorf("err %v, want a catalog that cannot be decoded", err)
	}
	if stdout, _, err := compatibility(t, "--offline-catalog", filepath.Join(t.TempDir(), "none.json")); err == nil || stdout != "" {
		t.Errorf("a missing file: %v, stdout %q; want an error alone", err, stdout)
	}
}
