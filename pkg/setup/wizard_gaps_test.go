package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/engine"
	"github.com/Flockadoo/flockadoo/pkg/verify"
)

// onLinux makes the wizard choose engines as on Linux, where a vllm row is
// served by vLLM.
func onLinux(t *testing.T) {
	t.Helper()
	old := hostGOOS
	t.Cleanup(func() { hostGOOS = old })
	hostGOOS = "linux"
}

func foundVLLM(t *testing.T) string {
	t.Helper()
	bin, _ := fakeServeBin(t, "0.34.0")
	detectEngine = func(kind engine.Kind) engine.Detected {
		return engine.Detected{Kind: kind, Found: true, Bin: bin}
	}
	return bin
}

// offline writes entries as an offline catalog.
func offline(t *testing.T, entries ...map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"object": "list", "data": entries})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "catalog.json")
	writeFile(t, path, string(raw))
	return path
}

func row(alias, service string, more map[string]any) map[string]any {
	e := map[string]any{"id": alias + service, "alias": alias, "service_type": service, "hf_repo": alias, "min_size_bytes": 1_000_000, "is_active": true}
	for k, v := range more {
		e[k] = v
	}
	return e
}

func pinnedRow(alias string) map[string]any {
	return row(alias, "vllm", map[string]any{"revisions": []map[string]any{
		{"service_type": "vllm", "hf_repo": alias, "hf_revision": curSHA, "status": "current", "size_bytes": 1000},
	}})
}

type wizardRun struct {
	cfg         *config.Config
	out, errOut string
	err         error
}

// runWizard runs the wizard on opts, answering its questions from in, and
// reads back the config it wrote.
func runWizard(t *testing.T, opts Options, in string) wizardRun {
	t.Helper()
	if opts.ConfigPath == "" {
		opts.ConfigPath = filepath.Join(t.TempDir(), "config.yaml")
	}
	var out, errOut bytes.Buffer
	err := Execute(opts, Streams{In: strings.NewReader(in), Out: &out, Err: &errOut})
	cfg, loadErr := config.Load(opts.ConfigPath)
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	return wizardRun{cfg, out.String(), errOut.String(), err}
}

// freePort skips where the machine already serves at the engine's usual
// address: the wizard would find that engine instead.
func freePort(t *testing.T, kind engine.Kind) {
	t.Helper()
	if engine.PortOpen(t.Context(), engine.DefaultURL(kind)) {
		t.Skip("something is listening at " + engine.DefaultURL(kind)) //nolint:forbidigo // needs the engine's usual port, which this machine's own engine has
	}
}

// The wizard pins the commit only when it is about to start the engine; the
// client pins at its own start otherwise, and a flock serves the flock's.
func TestTheWizardPinsACommitOnlyWhenItWillStartTheEngine(t *testing.T) {
	freePort(t, engine.KindVLLM)
	supported, _ := fakeServeBin(t, "0.34.0")
	old, _ := fakeServeBin(t, "0.29.2")
	for _, tc := range []struct {
		name, role, bin string
		noStart         bool
		pinned, auto    bool
	}{
		{name: "a Solo provider's engine", role: "single", bin: supported, pinned: true, auto: true},
		{name: "--no-start", role: "single", bin: supported, noStart: true, auto: true},
		{name: "no engine", role: "single"},
		{name: "an engine too old to serve", role: "single", bin: old},
		{name: "a flock's master", role: "master", bin: supported},
		{name: "a flock's worker", role: "worker", bin: supported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			onLinux(t)
			singlePlan(t)
			t.Setenv("HF_HUB_CACHE", t.TempDir())
			var got [][]string
			fakeFetch(t, 1000*sizedGB, &got)
			detectEngine = func(kind engine.Kind) engine.Detected {
				return engine.Detected{Kind: kind, Bin: tc.bin, Found: tc.bin != ""}
			}
			installEngine = func(context.Context, engine.Kind, string, io.Writer) error {
				t.Error("installed an engine")
				return nil
			}
			flockPlan = func(*config.Config) (flockSettings, error) {
				if tc.role == "single" {
					return flockSettings{Role: "single"}, nil
				}
				return flockSettings{Role: tc.role, Model: "org/m", ServiceType: "vllm", VLLMVersion: "0.34.0"}, nil
			}
			// "n" to every question: no install, no start.
			r := runWizard(t, Options{Engine: "vllm", Model: "org/m", APIKey: "k", OfflineCatalog: offline(t, pinnedRow("org/m")), NoStart: tc.noStart}, "n\n")
			if r.err != nil {
				t.Fatalf("%v\n%s\n%s", r.err, r.out, r.errOut)
			}
			want := ""
			if tc.pinned {
				want = curSHA
			}
			if r.cfg.Provider.HFRevision != want || len(got) != 0 {
				t.Errorf("hf_revision %q with downloads %v, want %q and none", r.cfg.Provider.HFRevision, got, want)
			}
			if r.cfg.Provider.AutoStart != tc.auto {
				t.Errorf("auto_start %v, want %v", r.cfg.Provider.AutoStart, tc.auto)
			}
			if strings.Contains(r.errOut, "Setup did not finish") || !strings.Contains(r.out, "Start the Flockadoo client:") {
				t.Errorf("setup does not end by saying how to start the client:\n%s\n%s", r.out, r.errOut)
			}
		})
	}
}

// Without a start, the commit of another model or engine is forgotten, and
// the served model's is kept.
func TestSetupWithoutAStartForgetsAnotherModelsCommit(t *testing.T) {
	for _, tc := range []struct{ name, model, engine, want string }{
		{"the same model and engine", "org/m", "vllm", oldSHA},
		{"another model", "org/before", "vllm", ""},
		{"another engine", "org/m", "llama_cpp", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			onLinux(t)
			singlePlan(t)
			foundVLLM(t)
			path := filepath.Join(t.TempDir(), "config.yaml")
			before := config.Defaults()
			before.Provider.Model, before.Provider.Engine, before.Provider.HFRevision = tc.model, tc.engine, oldSHA
			if err := config.Save(path, before); err != nil {
				t.Fatal(err)
			}
			r := runWizard(t, Options{ConfigPath: path, Engine: "vllm", Model: "org/m", APIKey: "k", OfflineCatalog: offline(t, pinnedRow("org/m")), NoStart: true}, "")
			if r.err != nil || r.cfg.Provider.HFRevision != tc.want {
				t.Errorf("hf_revision %q, %v; want %q", r.cfg.Provider.HFRevision, r.err, tc.want)
			}
		})
	}
}

// A start that fails ends setup with its reason, after the config is written.
func TestAFailedStartIsSetupsErrorAndTheConfigIsKept(t *testing.T) {
	freePort(t, engine.KindVLLM)
	onLinux(t)
	singlePlan(t)
	foundVLLM(t)
	var order []string
	useFit(t, &order, errDoesNotFit)
	r := runWizard(t, Options{Engine: "vllm", Model: "org/m", APIKey: "k", OfflineCatalog: offline(t, row("org/m", "vllm", nil)), Yes: true}, "")
	if !errors.Is(r.err, errDoesNotFit) {
		t.Errorf("err %v, want the refusal", r.err)
	}
	if r.cfg.Provider.Model != "org/m" || !strings.Contains(r.errOut, "Setup did not finish") {
		t.Errorf("model %q, stderr %q; want the config saved and the failure said", r.cfg.Provider.Model, r.errOut)
	}
}

// The join code is spent when the flock is prepared, so what that saved is on
// disk even when the rest of it failed.
func TestAFailedJoinKeepsTheNodeToken(t *testing.T) {
	onLinux(t)
	singlePlan(t)
	foundVLLM(t)
	errJoin := errors.New("test: Winglink did not start")
	old := prepareFlock
	t.Cleanup(func() { prepareFlock = old })
	prepareFlock = func(cfg *config.Config, _ *engine.Spec) error {
		cfg.Provider.FlockRole, cfg.Provider.NodeToken = "worker", "node-tok"
		return errJoin
	}
	r := runWizard(t, Options{Engine: "vllm", Model: "org/m", APIKey: "k", OfflineCatalog: offline(t, row("org/m", "vllm", nil)), NoStart: true}, "")
	if !errors.Is(r.err, errJoin) || r.cfg.Provider.NodeToken != "node-tok" {
		t.Errorf("err %v, saved token %q; want the join's error and the token", r.err, r.cfg.Provider.NodeToken)
	}
}

// A flock that cannot be read stops setup, unless the key can still serve
// alone.
func TestAnUnreadableFlockStopsSetup(t *testing.T) {
	errFlock := errors.New("test: spent join code")
	for role, want := range map[string]error{"": errFlock, "single": nil} {
		onLinux(t)
		singlePlan(t)
		foundVLLM(t)
		flockPlan = func(*config.Config) (flockSettings, error) { return flockSettings{Role: role}, errFlock }
		r := runWizard(t, Options{Engine: "vllm", Model: "org/m", APIKey: "k", OfflineCatalog: offline(t, row("org/m", "vllm", nil)), NoStart: true}, "")
		if !errors.Is(r.err, want) || want == nil && r.err != nil {
			t.Errorf("role %q: err %v, want %v", role, r.err, want)
		}
	}
}

// Only a worker is compared with the master, and only a difference is said.
func TestAWorkerIsWarnedAboutAnotherGPUThanTheMasters(t *testing.T) {
	old := localGPUProduct
	t.Cleanup(func() { localGPUProduct = old })
	localGPUProduct = func() string { return "NVIDIA GeForce RTX 5090" }
	for _, tc := range []struct {
		role, master string
		warned       bool
	}{
		{"worker", "NVIDIA GeForce RTX 4090", true},
		{"worker", "NVIDIA GeForce RTX 5090", false},
		{"master", "NVIDIA GeForce RTX 4090", false},
	} {
		onLinux(t)
		singlePlan(t)
		foundVLLM(t)
		flockPlan = func(*config.Config) (flockSettings, error) {
			return flockSettings{Role: tc.role, Model: "org/m", ServiceType: "vllm", VLLMVersion: "0.34.0", MasterGPU: tc.master}, nil
		}
		r := runWizard(t, Options{APIKey: "k", OfflineCatalog: offline(t, row("org/m", "vllm", nil))}, "")
		if r.err != nil {
			t.Fatal(r.err)
		}
		if warned := strings.Contains(r.errOut, "Mixed GPUs"); warned != tc.warned || !tc.warned && r.errOut != "" {
			t.Errorf("%s of a %s: stderr %q, want a warning: %v", tc.role, tc.master, r.errOut, tc.warned)
		}
	}
}

func TestPrintFlockShowsTheVersionWhenTheFlockHasOne(t *testing.T) {
	for version, want := range map[string]string{
		"":       "\nTeam Flock f\nModel: M (org/m)\n",
		"0.31.0": "\nTeam Flock f\nModel: M (org/m)\nvLLM: 0.31.0\n",
	} {
		var out strings.Builder
		printFlock(&out, flockSettings{Role: "master", Name: "f", Model: "org/m", DisplayName: "M", VLLMVersion: version})
		if out.String() != want {
			t.Errorf("printed %q, want %q", out.String(), want)
		}
	}
}

func TestModelLabel(t *testing.T) {
	for name, want := range map[string]string{"": "org/m", "ORG/M": "org/m", "M": "M (org/m)"} {
		if got := modelLabel(flockSettings{Model: "org/m", DisplayName: name}); got != want {
			t.Errorf("label of %q = %q, want %q", name, got, want)
		}
	}
}

// The key prompt offers the saved key, takes a pasted one, and never accepts
// the sample config's placeholder.
func TestTheAPIKeyPrompt(t *testing.T) {
	const placeholder = "your_api_key_here"
	for _, tc := range []struct {
		name, saved string
		in          io.Reader
		opts        Options
		want        string // empty: refused
		offered     bool
	}{
		{name: "a saved key, kept", saved: "sk-old", in: strings.NewReader("\n"), want: "sk-old", offered: true},
		{name: "a saved key, kept at the end of the input", saved: "sk-old", in: strings.NewReader(""), want: "sk-old", offered: true},
		{name: "a saved key, replaced", saved: "sk-old", in: strings.NewReader("sk-new\n"), want: "sk-new", offered: true},
		{name: "a saved key, broken input", saved: "sk-old", in: iotest.ErrReader(errTerminal), offered: true},
		{name: "no key", in: strings.NewReader("\n")},
		{name: "no key and no input", in: strings.NewReader("")},
		{name: "the placeholder", saved: placeholder, in: strings.NewReader("\n")},
		{name: "--yes without a key", opts: Options{Yes: true}},
		{name: "--yes with the placeholder", saved: placeholder, opts: Options{Yes: true}},
		{name: "--yes with a saved key", saved: "sk-old", opts: Options{Yes: true}, want: "sk-old"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PROVIDER_API_KEY", "")
			cfg := &config.Config{}
			cfg.Provider.APIKey = tc.saved
			var out bytes.Buffer
			err := applyAPIKey(cfg, tc.opts, Streams{In: tc.in, Out: &out})
			if tc.want == "" {
				if err == nil || !strings.Contains(err.Error(), "required") {
					t.Errorf("err %v with key %q, want a refusal", err, cfg.Provider.APIKey)
				}
			} else if err != nil || cfg.Provider.APIKey != tc.want {
				t.Errorf("key %q, %v; want %q", cfg.Provider.APIKey, err, tc.want)
			}
			if offered := strings.Contains(out.String(), "[keep current]"); offered != tc.offered {
				t.Errorf("asked %q, want the saved key offered: %v", out.String(), tc.offered)
			}
		})
	}
}

func TestSetupWithYesTakesTheSavedEngine(t *testing.T) {
	onLinux(t)
	for saved, want := range map[string]engine.Kind{"llama_cpp": engine.KindLlamaCpp, "": "", "nope": ""} {
		cfg := &config.Config{}
		cfg.Provider.Engine = saved
		got, err := applyEngine(cfg, Options{Yes: true}, Streams{Out: io.Discard})
		if got != want || (err == nil) != (want != "") || err != nil && !strings.Contains(err.Error(), "--engine is required") {
			t.Errorf("saved engine %q: %q, %v; want %q", saved, got, err, want)
		}
	}
}

func chooseModel(t *testing.T, cfg *config.Config, opts Options, in string) (verify.CatalogEntry, string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	entry, err := applyModel(cfg, opts, engine.KindVLLM, opts.CatalogURL, Streams{In: strings.NewReader(in), Out: &out, Err: &errOut})
	return entry, out.String(), errOut.String(), err
}

func TestTheModelIsChosenFromTheOnesThatFit(t *testing.T) {
	catalog := offline(t, row("org/a", "vllm", nil), row("org/b", "vllm", nil), row("org/c", "vllm", nil))
	for _, tc := range []struct{ name, saved, in, want string }{
		{"by number", "", "3\n", "org/c"},
		{"the first by default", "", "\n", "org/a"},
		{"the saved one by default", "org/b", "\n", "org/b"},
	} {
		cfg := &config.Config{}
		cfg.Provider.Model = tc.saved
		entry, out, errOut, err := chooseModel(t, cfg, Options{OfflineCatalog: catalog}, tc.in)
		if err != nil || entry.Alias != tc.want || entry.ID != tc.want+"vllm" || cfg.Provider.Model != tc.want {
			t.Errorf("%s: chose %q (row %q), config %q, %v; want %s", tc.name, entry.Alias, entry.ID, cfg.Provider.Model, err, tc.want)
		}
		if strings.Contains(out, "Filtered to") || errOut != "" {
			t.Errorf("%s: a filter or a warning is reported without one:\n%s\n%s", tc.name, out, errOut)
		}
	}
	if _, _, _, err := chooseModel(t, &config.Config{}, Options{OfflineCatalog: catalog}, "4\n"); err == nil || !strings.Contains(err.Error(), "invalid choice") {
		t.Errorf("choice 4 of 3: %v, want a refusal", err)
	}
	huge := offline(t, row("org/huge", "vllm", map[string]any{"min_size_bytes": int64(1e18)}))
	if _, _, _, err := chooseModel(t, &config.Config{}, Options{OfflineCatalog: huge}, "1\n"); err == nil || !strings.Contains(err.Error(), "no fitting models") {
		t.Errorf("only a model that does not fit: %v, want a refusal", err)
	}
}

func TestSetupWithYesTakesTheSavedModel(t *testing.T) {
	catalog := offline(t, row("org/a", "vllm", nil), row("org/b", "vllm", nil))
	for saved, want := range map[string]string{"org/b": "org/b", "org/gone": "", "": ""} {
		cfg := &config.Config{}
		cfg.Provider.Model = saved
		entry, _, _, err := chooseModel(t, cfg, Options{OfflineCatalog: catalog, Yes: true}, "")
		if entry.Alias != want || (err == nil) != (want != "") || err != nil && !strings.Contains(err.Error(), "--model is required") {
			t.Errorf("saved model %q: %q, %v; want %q", saved, entry.Alias, err, want)
		}
	}
}

// The catalog comes from the server, and the rows this engine cannot serve
// are left out and counted.
func TestTheCatalogIsFetchedAndFiltered(t *testing.T) {
	plat := catalogPlatform(t, row("org/a", "vllm", nil), row("org/metal", "vllm", map[string]any{"engines": []string{"vllm-metal"}}))
	entry, out, _, err := chooseModel(t, &config.Config{}, Options{CatalogURL: plat.URL, Model: "org/a"}, "")
	if err != nil || entry.Alias != "org/a" {
		t.Fatalf("chose %q, %v", entry.Alias, err)
	}
	for _, want := range []string{"Loaded 2 models from " + plat.URL, "Filtered to 1 models supported by vLLM"} {
		if !strings.Contains(out, want) {
			t.Errorf("output does not say %q:\n%s", want, out)
		}
	}
	down := stoppedEngine(t)
	if _, out, _, err = chooseModel(t, &config.Config{}, Options{CatalogURL: down, Model: "org/a"}, ""); err == nil || strings.Contains(out, "Loaded") {
		t.Errorf("a server that is down: %v after %q, want an error", err, out)
	}
}

func TestSetupSavesTheRepoOnlyWhenItIsNotTheAlias(t *testing.T) {
	for repo, want := range map[string]string{"": "", "org/m": "", "org/m-weights": "org/m-weights"} {
		cfg := &config.Config{}
		cfg.Provider.HFRepo = "org/before"
		applyServeOpts(cfg, verify.CatalogEntry{Alias: "org/m"}, repo)
		if cfg.Provider.HFRepo != want {
			t.Errorf("repo %q saved as %q, want %q", repo, cfg.Provider.HFRepo, want)
		}
	}
}

func modelsServer(t *testing.T, notReady int32) *httptest.Server {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) <= notReady {
			_, _ = io.WriteString(w, `{"data":[]}`)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"org/m"}]}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// An engine that already serves, or is starting, is not started again.
func TestTheWizardLeavesARunningEngineAlone(t *testing.T) {
	const later = "The model is not downloaded yet."
	for _, tc := range []struct {
		name     string
		notReady int32
		download func(context.Context) error
		want     []string
		not      string
	}{
		{"serving", 0, nil, []string{"is already running at"}, later},
		{"serving, the model not on disk", 0, func(context.Context) error { return errors.New("downloaded") }, []string{"is already running at", later}, "Engine is ready"},
		{"starting", 1, nil, []string{"is already starting at", "Engine is ready at"}, "is already running at"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var order []string
			recordStarts(t, &order)
			cfg := startConfig(t)
			cfg.Provider.LLMURL = modelsServer(t, tc.notReady).URL
			var out strings.Builder
			if err := maybeStart(engine.KindVLLM, vllmSpec, cfg, Options{Yes: true}, true, Streams{Out: &out, Err: &out}, tc.download); err != nil {
				t.Fatal(err)
			}
			if len(order) != 0 {
				t.Errorf("started another engine: %v", order)
			}
			for _, want := range tc.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("output does not say %q:\n%s", want, out.String())
				}
			}
			if strings.Contains(out.String(), tc.not) {
				t.Errorf("output says %q:\n%s", tc.not, out.String())
			}
		})
	}
}

// serveAt answers as an engine serving org/m at addr, freed a moment ago.
func serveAt(t *testing.T, url string) {
	t.Helper()
	ln, err := net.Listen("tcp", strings.TrimPrefix(url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"org/m"}]}`)
	}))
	_ = srv.Listener.Close()
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)
}

// The wizard waits for the engine it started: it is ready, or it died and
// setup says where its log is.
func TestTheWizardWaitsForTheEngineItStarted(t *testing.T) {
	for _, dies := range []bool{false, true} {
		cfg := startConfig(t)
		model := "org/m"
		if dies {
			cfg.Provider.Model, model = "", "the model"
		}
		old := startDetached
		t.Cleanup(func() { startDetached = old })
		startDetached = func(engine.Spec, string) (<-chan error, error) {
			exited := make(chan error, 1)
			if dies {
				exited <- errors.New("exit status 1")
			} else {
				serveAt(t, cfg.Provider.LLMURL)
			}
			return exited, nil
		}
		var out strings.Builder
		err := maybeStart(engine.KindVLLM, vllmSpec, cfg, Options{Yes: true}, true, Streams{Out: &out, Err: &out}, nil)
		if !strings.Contains(out.String(), "Waiting for "+model+" to finish downloading") {
			t.Errorf("dies %v: output does not say what it waits for:\n%s", dies, out.String())
		}
		ready := strings.Contains(out.String(), "Engine is ready at "+cfg.Provider.LLMURL)
		if dies && (err == nil || ready || !strings.Contains(err.Error(), engine.LogPath(cfg.Logging.LogDir))) || !dies && (err != nil || !ready) {
			t.Errorf("dies %v: err %v\n%s", dies, err, out.String())
		}
	}
}

// ensureEngine installs only what it must, and asks a Solo operator first.
func TestEnsureEngineInstallsOnlyWhatItMust(t *testing.T) {
	supported, _ := fakeServeBin(t, "0.34.0")
	old, _ := fakeServeBin(t, "0.29.2")
	silent := filepath.Join(t.TempDir(), "vllm") // its version cannot be read
	for _, tc := range []struct {
		name, bin, unusable string
		role, pin           string
		opts                Options
		external            bool
		in                  string
		installed           string // "" for none, else the release
		asked               string
	}{
		{name: "a supported vLLM", bin: supported, opts: Options{Yes: true}},
		{name: "the flock's own release", bin: supported, role: "worker", pin: "0.34.0"},
		{name: "a release that cannot be read", bin: silent, role: "worker", pin: "0.34.0"},
		{name: "another release than the flock's", bin: supported, role: "worker", pin: "0.31.0", in: "n\n", installed: "0.31.0"},
		{name: "an old vLLM with --yes", bin: old, opts: Options{Yes: true}, in: "n\n", installed: "current"},
		{name: "an old vLLM the operator runs", bin: old, external: true, opts: Options{Yes: true}},
		{name: "none, agreed", in: "y\n", installed: "current", asked: "vLLM is not installed. Install it now?"},
		{name: "none, declined", in: "n\n", asked: "vLLM is not installed. Install it now?"},
		{name: "none, --install", opts: Options{Install: true}, in: "n\n", installed: "current"},
		{name: "none, --yes", opts: Options{Yes: true}, in: "y\n"},
		{name: "none, on a worker", role: "worker", pin: "0.31.0", in: "n\n", installed: "0.31.0"},
		{name: "a broken one", bin: "/x/vllm", unusable: "no python", in: "y\n", installed: "current", asked: "vLLM at /x/vllm cannot run (no python). Reinstall it now?"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			singlePlan(t)
			installed := ""
			detectEngine = func(kind engine.Kind) engine.Detected {
				if installed != "" {
					return engine.Detected{Kind: kind, Found: true, Bin: "/new/vllm"}
				}
				return engine.Detected{Kind: kind, Bin: tc.bin, Found: tc.bin != "" && tc.unusable == "", Unusable: tc.unusable}
			}
			installEngine = func(_ context.Context, _ engine.Kind, version string, _ io.Writer) error {
				installed = engine.FirstNonEmpty(version, "current")
				return nil
			}
			var out, errOut bytes.Buffer
			got, err := ensureEngine(&config.Config{}, tc.opts, engine.KindVLLM, flockSettings{Role: tc.role, VLLMVersion: tc.pin}, tc.external, Streams{In: strings.NewReader(tc.in), Out: &out, Err: &errOut})
			if err != nil || installed != tc.installed || got.unsupported {
				t.Errorf("installed %q (unsupported %v), %v; want %q", installed, got.unsupported, err, tc.installed)
			}
			if asked := strings.Contains(out.String(), "(Y/n)"); asked != (tc.asked != "") || !strings.Contains(out.String(), tc.asked) {
				t.Errorf("output %q, want the question %q", out.String(), tc.asked)
			}
			if want := tc.installed != "" || got.Found; got.autoStart != want {
				t.Errorf("starts on its own: %v, want %v", got.autoStart, want)
			}
		})
	}
}

func TestEnsureEngineStopsWhenItCannotAsk(t *testing.T) {
	noEngine(t)
	_, err := ensureEngine(&config.Config{}, Options{}, engine.KindVLLM, flockSettings{}, false, Streams{In: iotest.ErrReader(errTerminal), Out: io.Discard, Err: io.Discard})
	if !errors.Is(err, errTerminal) {
		t.Errorf("err %v, want the terminal's", err)
	}
}
