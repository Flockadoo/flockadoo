//go:build !windows

package setup

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/internal/hfget"
	"github.com/Flockadoo/flockadoo/internal/testenv/fakeplatform"
	"github.com/Flockadoo/flockadoo/pkg/engine"
	"github.com/Flockadoo/flockadoo/pkg/verify"
	"github.com/Flockadoo/flockadoo/pkg/winglink"
)

func script(t *testing.T, path, body string) {
	t.Helper()
	writeFile(t, path, "#!/bin/sh\n"+body)
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

// fakeHF puts a uv first on PATH that builds a venv holding an hf which
// records its arguments, so neither is ever downloaded. It returns the home
// folder and the record.
func fakeHF(t *testing.T) (home, record string) {
	t.Helper()
	home, record = t.TempDir(), filepath.Join(t.TempDir(), "hf-ran")
	t.Setenv("HOME", home)
	for _, key := range []string{"HF_HUB_CACHE", "HUGGINGFACE_HUB_CACHE", "HF_HOME", "XDG_CACHE_HOME", "FLOCKADOO_URL"} {
		t.Setenv(key, "")
	}
	bin := t.TempDir()
	script(t, filepath.Join(bin, "hf"), `echo "$@" >> '`+record+"'\n")
	script(t, filepath.Join(bin, "uv"), `[ "$1" = venv ] || exit 0
for dir; do :; done
/bin/mkdir -p "$dir/bin" && /bin/cp '`+filepath.Join(bin, "hf")+`' "$dir/bin/hf"
`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return home, record
}

func ran(t *testing.T, record string) string {
	t.Helper()
	b, err := os.ReadFile(record)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(b)
}

func smallRevision() map[string]any {
	return row("org/m", "vllm", map[string]any{"revisions": []map[string]any{
		{"service_type": "vllm", "hf_repo": "org/m", "hf_revision": curSHA, "status": "current"},
	}})
}

func savedVLLM(t *testing.T, path, url string) {
	t.Helper()
	cfg := config.Defaults()
	cfg.Provider.URL, cfg.Provider.APIKey, cfg.Provider.Engine, cfg.Provider.Model = url, "k", "vllm", "org/m"
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
}

func model(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := RunModel(t.Context(), args, Streams{In: strings.NewReader(""), Out: &out, Err: &errOut})
	return out.String(), errOut.String(), err
}

// `flockadoo model` with the config in its usual place: download runs the
// client's own hf and remembers the commit, list and verify read it back.
func TestModelDownloadsListsAndVerifiesWithTheClientsOwnHF(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root is refused a download without HF_HUB_CACHE") //nolint:forbidigo // the test is of an ordinary user, which root is not
	}
	home, record := fakeHF(t)
	plat := catalogPlatform(t, smallRevision())
	path := filepath.Join(home, ".config", "flockadoo", "config.yaml")
	savedVLLM(t, path, plat.URL)

	if out, _, err := model(t, "download"); err != nil {
		t.Fatalf("download: %v\n%s", err, out)
	}
	if got := ran(t, record); !strings.HasPrefix(got, "download org/m --revision "+curSHA) {
		t.Errorf("hf ran %q, want the current commit downloaded", got)
	}
	if cfg, err := config.Load(path); err != nil || cfg.Provider.HFRevision != curSHA {
		t.Errorf("the commit was not remembered: %v", err)
	}

	hub := filepath.Join(home, ".cache", "huggingface", "hub")
	snap := filepath.Join(hub, verify.HFRepoToCacheDir("org/m"), "snapshots", curSHA)
	writeFile(t, filepath.Join(snap, "config.json"), `{"model_type":"m"}`)
	out, errOut, err := model(t, "list")
	if l := line(out, curSHA); err != nil || !strings.HasPrefix(l, "org/m ") || !strings.Contains(l, "current") || errOut != "" {
		t.Errorf("list = %v\n%s\n%s", err, out, errOut)
	}

	header := `{"__metadata__":{},"w":{"dtype":"F32","shape":[1],"data_offsets":[0,4]}}`
	writeFile(t, filepath.Join(snap, "model.safetensors"), string(rune(len(header)))+strings.Repeat("\x00", 7)+header+"\x00\x00\x00\x00")
	if out, _, err = model(t, "verify"); err != nil || !strings.Contains(out, "verified (current)") {
		t.Errorf("verify = %v\n%s", err, out)
	}
	if n := len(plat.Requests(http.MethodPost, "/api/provider/verify-model")); n != 1 {
		t.Errorf("asked the server %d times, want once", n)
	}
	if out, _, err = model(t, "list"); err != nil || !strings.Contains(line(out, curSHA), "verified 2") {
		t.Errorf("the verdict was not kept: %v\n%s", err, out)
	}
}

func TestModelLoginRunsTheClientsOwnHF(t *testing.T) {
	_, record := fakeHF(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if _, _, err := model(t, "--config", path, "login"); err != nil {
		t.Fatal(err)
	}
	if got := ran(t, record); got != "auth login\n" {
		t.Errorf("hf ran %q, want auth login", got)
	}
}

// Without the hf program nothing is downloaded, and the reason is passed on.
func TestModelStopsWithoutTheHFProgram(t *testing.T) {
	home, record := fakeHF(t)
	bin := t.TempDir()
	script(t, filepath.Join(bin, "uv"), "exit 3\n")
	t.Setenv("PATH", bin)
	if err := hfDownload(io.Discard)(t.Context(), "org/m", curSHA, nil); err == nil || !strings.Contains(err.Error(), filepath.Join(home, ".venv-hf")) {
		t.Errorf("err %v, want the venv that could not be made", err)
	}
	if _, _, err := model(t, "--config", filepath.Join(home, "c.yaml"), "login"); err == nil || !strings.Contains(err.Error(), ".venv-hf") {
		t.Errorf("login: err %v, want the venv that could not be made", err)
	}
	if got := ran(t, record); got != "" {
		t.Errorf("hf ran %q", got)
	}
	t.Setenv("HOME", "")
	if _, err := hfProgram(t.Context(), io.Discard); err == nil {
		t.Error("no home folder, and no error")
	}
}

// With too little space the start stops before hf runs.
func TestTheStartChecksTheSpaceBeforeItDownloads(t *testing.T) {
	_, record := fakeHF(t)
	cfg := vllmConfig("")
	cfg.Provider.URL = revisionPlatform(t).URL
	if err := startRevision("", io.Discard)(t.Context(), cfg); !errors.Is(err, hfget.ErrNoSpace) {
		t.Errorf("err %v, want no space for an exabyte", err)
	}
	if got := ran(t, record); got != "" {
		t.Errorf("hf ran %q", got)
	}
}

func TestModelReadsTheConfigItIsGiven(t *testing.T) {
	home, _ := fakeHF(t)
	t.Setenv("HF_HUB_CACHE", t.TempDir()) // root is refused a download without it
	down := fakeplatform.New(t, "k")
	down.Set(http.MethodGet, "/api/models/approved-builds", fakeplatform.JSON(http.StatusInternalServerError, map[string]string{"error": "database down"}))
	usual := filepath.Join(home, ".config", "flockadoo", "config.yaml")
	savedVLLM(t, usual, catalogPlatform(t, smallRevision()).URL)
	given := filepath.Join(home, "given.yaml")
	savedVLLM(t, given, down.URL)
	broken := filepath.Join(home, "broken.yaml")
	writeFile(t, broken, "provider: [")
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"list without a catalog", []string{"--config", given, "list"}, "database down"},
		{"download without a catalog", []string{"--config", given, "download"}, "database down"},
		{"a broken config", []string{"--config", broken, "list"}, "parse configuration"},
		{"an unknown flag", []string{"--now"}, "-now"},
	} {
		if _, _, err := model(t, tc.args...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v, want %q", tc.name, err, tc.want)
		}
	}
	if out, _, err := model(t, "list"); err != nil || !strings.Contains(out, "No model the catalog lists") {
		t.Errorf("list from the usual config = %v\n%s", err, out)
	}
	if _, errOut, err := model(t, "--help"); err != nil || !strings.Contains(errOut, "Usage: flockadoo model") {
		t.Errorf("--help = %v, %q; want the usage", err, errOut)
	}
}

// The ignored cache setting is warned about on stderr; a cache that cannot be
// found is an error.
func TestModelWarnsAboutAnIgnoredCacheSetting(t *testing.T) {
	home, _ := fakeHF(t)
	path := filepath.Join(home, "config.yaml")
	writeFile(t, path, "provider:\n  engine: vllm\n  model: org/m\n  url: "+catalogPlatform(t, smallRevision()).URL+"\n  hf_hub_cache: /data/models\n")
	if _, errOut, err := model(t, "--config", path, "list"); err != nil || !strings.HasPrefix(errOut, "Warning: ") || !strings.Contains(errOut, "/data/models") {
		t.Errorf("list = %v, stderr %q; want the warning", err, errOut)
	}
	t.Setenv("HOME", "")
	if _, _, err := model(t, "--config", path, "list"); err == nil || strings.Contains(err.Error(), "catalog") {
		t.Errorf("no home folder: err %v, want the cache that cannot be found", err)
	}
}

// A link whose file is gone adds nothing to the size of a snapshot.
func TestSnapshotSizeLeavesOutABrokenLink(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a"), "123")
	if err := os.Symlink(filepath.Join(dir, "gone"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if got := snapshotSize(dir); got != 3 {
		t.Errorf("size %d, want 3", got)
	}
}

// An engine whose interpreter is gone is said to be broken, not missing.
func TestTheStartTellsABrokenEngineFromAMissingOne(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	start := func() string {
		cfg := vllmConfig("")
		cfg.Provider.LLMURL = stoppedEngine(t)
		var out bytes.Buffer
		if err := ensureOnStart(t.Context(), cfg, Streams{In: strings.NewReader(""), Out: &out}, false); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if out := start(); !strings.Contains(out, "vLLM is not installed") {
		t.Errorf("no engine: %q", out)
	}
	bin := filepath.Join(home, ".venv-vllm", "bin", "vllm")
	writeFile(t, bin, "#!/nowhere/python\n")
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if out := start(); !strings.Contains(out, "vLLM at "+bin+" cannot run (") {
		t.Errorf("a broken engine: %q", out)
	}
}

// noWinglink makes Winglink's bring-up fail before it changes anything: it is
// not installed here, and there is no sudo to install it with.
func noWinglink(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root could install Winglink") //nolint:forbidigo // the bring-up must fail, and as root it needs no sudo
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	if cli, err := winglink.CLI(); err == nil {
		t.Skip("Winglink is installed at " + cli) //nolint:forbidigo // the bring-up must fail, and here it would use this machine's own Winglink
	}
}

const (
	joinRoute     = "POST /api/provider/network/join"
	enrollRoute   = "POST /api/provider/network/enroll"
	masterIPRoute = "POST /api/provider/network/ip"
	workerIPRoute = "POST /api/provider/network/node/ip"
)

// When Winglink does not come up, setup and a later start stop there: the
// server is told no address, and what the join gave is kept for the next run.
func TestAFlockMemberWithoutWinglinkReportsNoAddress(t *testing.T) {
	enrolled := func(token, key string) flockReply {
		return answer(map[string]any{"node_token": token, "auth_key": key, "login_server": "https://login.example"})
	}
	for _, tc := range []struct {
		name, key, role, token string
		replies                map[string]flockReply
		run                    func(t *testing.T, cfg *config.Config) error
		enrolments             int
		wantRole, wantToken    string
	}{
		{
			name: "a new worker", key: "join-abc", run: prepare,
			replies:  map[string]flockReply{joinRoute: enrolled("node-1", "auth-1")},
			wantRole: "worker", wantToken: "node-1",
		},
		{
			name: "a new worker without a one-shot key", key: "join-abc", run: prepare,
			replies:  map[string]flockReply{joinRoute: enrolled("node-1", "")},
			wantRole: "worker", wantToken: "node-1",
		},
		{
			name: "a new master", key: "sk-owner", run: prepare, enrolments: 1,
			replies:  map[string]flockReply{enrollRoute: enrolled("node-1", "auth-1")},
			wantRole: "master", wantToken: "node-1",
		},
		{
			// The earlier run saved a token and then failed: its one-shot key is
			// gone, so setup enrols again for a new one.
			name: "a master whose earlier join failed", key: "sk-owner", role: "master", token: "node-old", run: prepare, enrolments: 1,
			replies:  map[string]flockReply{enrollRoute: enrolled("node-2", "auth-2")},
			wantRole: "master", wantToken: "node-2",
		},
		{
			name: "the same, and the server refuses", key: "sk-owner", role: "master", token: "node-old", run: prepare, enrolments: 1,
			wantRole: "master", wantToken: "node-old",
		},
		{
			name: "a worker set up again", key: "join-abc", role: "worker", token: "node-old", run: prepare,
			replies:  map[string]flockReply{"GET " + nodeEnginePath: answer(map[string]any{})},
			wantRole: "worker", wantToken: "node-old",
		},
		{
			name: "a worker's later start", key: "join-abc", role: "worker", token: "node-old", run: refresh,
			replies:  map[string]flockReply{"GET " + nodeEnginePath: answer(map[string]any{})},
			wantRole: "worker", wantToken: "node-old",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			noWinglink(t)
			srv, cfg := newFlockServer(t)
			srv.set("GET "+sessionPath, answer(flockSession))
			for route, reply := range tc.replies {
				srv.set(route, reply)
			}
			cfg.Provider.APIKey, cfg.Provider.FlockRole, cfg.Provider.NodeToken = tc.key, tc.role, tc.token
			err := tc.run(t, cfg)
			if err == nil || !strings.Contains(err.Error(), "winglink") {
				t.Errorf("err %v, want Winglink's", err)
			}
			if got := len(srv.bearers(enrollRoute)); got != tc.enrolments {
				t.Errorf("enrolled %d times, want %d", got, tc.enrolments)
			}
			if got := slices.Concat(srv.bearers(masterIPRoute), srv.bearers(workerIPRoute)); len(got) != 0 {
				t.Errorf("reported an address %d times", len(got))
			}
			if cfg.Provider.FlockRole != tc.wantRole || cfg.Provider.NodeToken != tc.wantToken {
				t.Errorf("role %q, token %q; want %q, %q", cfg.Provider.FlockRole, cfg.Provider.NodeToken, tc.wantRole, tc.wantToken)
			}
		})
	}
}

func prepare(_ *testing.T, cfg *config.Config) error { return prepareFlockReal(cfg, &engine.Spec{}) }

func refresh(t *testing.T, cfg *config.Config) error { return refreshFlockEngine(t.Context(), cfg) }

// Without a terminal on stdin the wizard reads the controlling terminal, and
// stdin when there is none.
func TestTheWizardReadsTheTerminalOrStdin(t *testing.T) {
	stdin, err := os.Create(filepath.Join(t.TempDir(), "in"))
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = stdin
	t.Cleanup(func() { os.Stdin = old; _ = stdin.Close() })

	terminal, ttyErr := os.Open("/dev/tty")
	if ttyErr == nil {
		_ = terminal.Close()
	}
	in, closer, err := inputReader()
	if err != nil {
		t.Fatal(err)
	}
	if closer != nil {
		t.Cleanup(func() { _ = closer.Close() })
	}
	if fromStdin := in == io.Reader(stdin); fromStdin != (ttyErr != nil) || fromStdin != (closer == nil) {
		t.Errorf("reads stdin: %v, to be closed: %v; a terminal opens: %v", fromStdin, closer != nil, ttyErr == nil)
	}
}

func TestAFileHasNoTerminalWidth(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	if termWidth(f) != 0 || termWidth(nil) != 0 {
		t.Errorf("width %d of a file, %d of none; want 0", termWidth(f), termWidth(nil))
	}
}
