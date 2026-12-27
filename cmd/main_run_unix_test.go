//go:build !windows

package main

import (
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Flockadoo/flockadoo/internal/testenv/fakeengine"
	"github.com/Flockadoo/flockadoo/internal/testenv/fakegateway"
	"github.com/Flockadoo/flockadoo/internal/testenv/fakeplatform"
	"github.com/Flockadoo/flockadoo/pkg/logger"
)

// commandLine is what the client was started with. PATH is empty, so the
// client can find no engine, no GPU tool and no Winglink on this machine.
func commandLine(t *testing.T, args ...string) {
	t.Helper()
	old := os.Args
	os.Args = append([]string{"flockadoo"}, args...)
	t.Setenv("PATH", t.TempDir())
	t.Cleanup(func() {
		os.Args = old
		logger.SetDefaultLogger(nil)
	})
}

// Each command runs itself, and not the client or another command. A command
// that fails ends the process, which would fail this test too.
func TestEachCommandRunsItself(t *testing.T) {
	home := emptyHome(t)
	platform := fakeplatform.New(t, "test-key")
	config := writeConfig(t, filepath.Join(home, ".config", "flockadoo"), "provider:\n  url: "+platform.URL+"\n")
	for command, want := range map[string]string{
		"compatibility --help":              "flockadoo compatibility",
		"setup --help":                      "flockadoo setup",
		"model --help":                      "flockadoo model",
		"flock --help":                      "flockadoo flock",
		"update --check --config " + config: "is up to date.",
		"benchmark --config " + config:      "benchmark requested",
	} {
		commandLine(t, strings.Fields(command)...)
		stdout, stderr := output(t, main)
		if said := stdout + stderr; !strings.Contains(said, want) {
			t.Errorf("%s: printed %q, want %q in it", command, said, want)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(config), "benchmark.force")); err != nil {
		t.Errorf("the benchmark was not asked for: %v", err)
	}
	if n := len(platform.AllRequests()); n != 1 {
		t.Errorf("%d requests to the platform, want the one of update --check", n)
	}
}

// TestMain makes os.Exit(0) panic in a test, as go test does, also when the test binary is run directly.
func TestMain(m *testing.M) {
	if err := flag.Set("test.paniconexit0", "true"); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

// `flockadoo help` and `-- --help` print the help and start nothing.
func TestHelpStartsNothing(t *testing.T) {
	emptyHome(t)
	for _, args := range [][]string{{"help"}, {"--", "--help"}} {
		commandLine(t, args...)
		stdout, _ := output(t, func() {
			defer func() {
				if r := recover(); r == nil || !strings.Contains(fmt.Sprint(r), "os.Exit(0)") {
					t.Errorf("%v: ended with %v, want a clean exit", args, r)
				}
			}()
			main()
		})
		if stdout != helpText {
			t.Errorf("%v: printed %q, want the help", args, stdout)
		}
	}
}

// fakeWorld is a platform with a gateway, and an engine that already runs.
type fakeWorld struct {
	platform *fakeplatform.Platform
	gateway  *fakegateway.Gateway
	logDir   string
	port     int
	config   string // the config file's text
}

func newFakeWorld(t *testing.T, engineVersion, served string) *fakeWorld {
	t.Helper()
	const key = "test-key"
	w := &fakeWorld{platform: fakeplatform.New(t, key), gateway: fakegateway.New(t, key), logDir: t.TempDir()}
	w.platform.Set(http.MethodGet, "/api/models/approved-builds", fakeplatform.JSON(http.StatusOK, map[string]any{
		"object": "list", "data": []any{map[string]any{"id": "e1", "alias": "m", "service_type": "vllm", "is_active": true}},
	}))
	engine := fakeengine.VLLM(t, fakeengine.Model(served), fakeengine.Version(engineVersion))

	// The client knows one address; the gateway is a path on it.
	proxyTo := func(address string) http.Handler {
		u, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		return httputil.NewSingleHostReverseProxy(u)
	}
	mux := http.NewServeMux()
	mux.Handle("/api/connect/ws", proxyTo(w.gateway.URL))
	mux.Handle("/", proxyTo(w.platform.URL))
	front := httptest.NewServer(mux)
	t.Cleanup(front.Close)

	weights := t.TempDir()
	header := `{"w":{"dtype":"F32","shape":[1],"data_offsets":[0,4]}}`
	tensors := append(binary.LittleEndian.AppendUint64(nil, uint64(len(header))), header+"\x00\x00\x00\x00"...)
	for name, data := range map[string][]byte{"config.json": []byte(`{"model_type":"test"}`), "model.safetensors": tensors} {
		if err := os.WriteFile(filepath.Join(weights, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	w.port = free.Addr().(*net.TCPAddr).Port
	_ = free.Close()
	// A limit in the config keeps the benchmark out of these tests
	// (capacity_wiring_test.go has it).
	w.config = fmt.Sprintf(`server: {port: %d, max_concurrent_inference: 2}
logging: {log_dir: %q}
provider: {api_key: %s, url: %q, engine: vllm, llm_url: %q, model: m, model_path: %q}
`, w.port, w.logDir, key, front.URL, engine.URL, weights)
	return w
}

// run runs main until the client is connected, has reported its health and
// had its model verified. Then it interrupts it and waits for main to return.
// It returns what was printed and every logged message.
func (w *fakeWorld) run(t *testing.T) (stdout, stderr string, logged []string) {
	t.Helper()
	// Until main listens for the interrupt, it must not end the test binary.
	guard := make(chan os.Signal, 1)
	signal.Notify(guard, syscall.SIGINT)
	defer signal.Stop(guard)
	stdout, stderr = output(t, func() {
		done := make(chan struct{})
		go func() {
			defer close(done)
			main()
		}()
		w.gateway.AwaitSession(t)
		w.platform.AwaitRequests(t, http.MethodPost, "/api/provider/health", 1)
		w.platform.AwaitRequests(t, http.MethodPost, "/api/provider/verify-model", 1)
		w.dashboardUp(t)

		// The client gives a connection in use time to end when it stops.
		conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", w.port))
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(500*time.Millisecond, func() { _ = conn.Close() })

		deadline := time.After(20 * time.Second)
		for {
			if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
				return
			case <-deadline:
				t.Fatal("the client did not stop")
			case <-time.After(5 * time.Second):
			}
		}
	})
	raw, err := os.ReadFile(filepath.Join(w.logDir, "flockadoo.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var entry struct {
			Msg string `json:"msg"`
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		logged = append(logged, entry.Msg)
	}
	return stdout, stderr, logged
}

func (w *fakeWorld) dashboardUp(t *testing.T) {
	t.Helper()
	for range 500 {
		if dashboardReady(t.Context(), fmt.Sprintf("http://127.0.0.1:%d/", w.port)) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the dashboard did not open")
}

func messages(logged []string, prefix string) (n int) {
	for _, m := range logged {
		if strings.HasPrefix(m, prefix) {
			n++
		}
	}
	return n
}

// The client with no arguments: it reads the config in the home folder,
// serves through the engine that runs, connects, reports and shows the
// dashboard. An interrupt stops it cleanly. With nothing wrong it warns of
// nothing.
func TestTheClientRunsAndStops(t *testing.T) {
	home := emptyHome(t)
	w := newFakeWorld(t, "0.34.0", "m")
	writeConfig(t, filepath.Join(home, ".config", "flockadoo"), w.config)
	commandLine(t)
	stdout, stderr, logged := w.run(t)

	for _, want := range []string{"vLLM is running at", "FLOCKADOO PROVIDER CLIENT"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("printed %q, want %q in it", stdout, want)
		}
	}
	if stderr != "" {
		t.Errorf("warned %q", stderr)
	}
	for _, want := range []string{
		"Loaded approved model catalog", "Hugging Face cache",
		"Continuing without GPU monitoring", // PATH is empty
		"Draining: ", "Shutting down gracefully",
	} {
		if messages(logged, want) != 1 {
			t.Errorf("logged %q %d times, want once", want, messages(logged, want))
		}
	}
	for _, m := range logged {
		if m == "" {
			t.Error("logged an empty line")
		}
	}
	for _, unwanted := range []string{
		"Failed to fetch approved model catalog", "Not serving: ", "inference engine not ready", "vLLM memory share",
		"Server failed", "drain ended", "Could not tell the server",
	} {
		if messages(logged, unwanted) != 0 {
			t.Errorf("logged %q", unwanted)
		}
	}
}

// --config names another config. The client warns about a flag this system
// does not have, and about an engine it will not serve through, and runs. An
// argument it does not know is not taken for a request for help. The configured
// model is verified in the background, whatever the engine serves.
func TestTheClientRunsWithWarnings(t *testing.T) {
	emptyHome(t)
	w := newFakeWorld(t, "0.29.2", "other")
	commandLine(t, "--config", writeConfig(t, t.TempDir(), w.config), "--tray", "stray")
	_, stderr, logged := w.run(t)
	for _, want := range []string{
		"--tray is only supported on Windows; using console\n",
		"warning: the client will not serve through this engine: ",
	} {
		if strings.Count(stderr, want) != 1 {
			t.Errorf("warned %q, want %q in it once", stderr, want)
		}
	}
	if messages(logged, "Not serving: ") == 0 {
		t.Error("the refused engine is not logged")
	}
}
